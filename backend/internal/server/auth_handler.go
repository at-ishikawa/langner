package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/factory"
)

const (
	// stateCookieName holds the short-lived signed OAuth CSRF state. This is the
	// ONLY browser cookie langner uses — it is same-site to the API host during
	// the Google redirect and is NOT an app session (the session cookie is gone;
	// the SPA authenticates with a bearer access token held in memory).
	stateCookieName = "langner_oauth_state"

	stateTTL = 10 * time.Minute

	// webRefreshTokenTTL is the rolling lifetime of a web session's refresh
	// token — long enough to keep a signed-in user from re-authing for weeks
	// (matches the CLI refresh TTL). The access token stays short-lived (24h);
	// the SPA silently refreshes against it.
	webRefreshTokenTTL = 30 * 24 * time.Hour
)

// AuthHandler serves the plain-HTTP endpoints of the Google-OAuth flow. These
// are registered on the mux OUTSIDE the connect interceptor so an
// unauthenticated user can reach them to sign in. On a successful web sign-in it
// mints a langner access JWT and delivers it to the SPA in the URL fragment
// (no session cookie, no refresh token for the web). When the signed OAuth
// state carries a device user_code (the CLI device flow), the callback approves
// that device row from the just-verified identity instead (M3).
type AuthHandler struct {
	authenticator  auth.Authenticator
	tokens         *auth.TokenSigner
	state          *auth.StateSigner
	users          *auth.UserRepository
	deviceCodes    *auth.CLIDeviceCodeRepository
	refreshTokens  *auth.CLIRefreshTokenRepository
	credentials    *auth.CredentialsRepository
	frontendURL    string
	allowedOrigins []string
	cookieSecure   bool
	cookieSameSite http.SameSite
	now            func() time.Time
	// onCredentialChange, when set, is called with the user id after their LLM
	// credentials are added/rotated/deleted so a cached inference client is
	// dropped and the new key takes effect immediately (not after the resolver's
	// cache TTL). Nil in tests / when no caching resolver is wired.
	onCredentialChange func(userID int64)
}

// SetCredentialInvalidator wires the hook called after a user's LLM credentials
// change. Set once at construction in serverapp; nil-safe if never set.
func (h *AuthHandler) SetCredentialInvalidator(fn func(userID int64)) {
	h.onCredentialChange = fn
}

func (h *AuthHandler) invalidateCredential(userID int64) {
	if h.onCredentialChange != nil {
		h.onCredentialChange(userID)
	}
}

// AuthHandlerConfig wires an AuthHandler.
type AuthHandlerConfig struct {
	Authenticator auth.Authenticator
	Tokens        *auth.TokenSigner
	State         *auth.StateSigner
	Users         *auth.UserRepository
	// Credentials loads the signed-in user's stored LLM provider/model for
	// /auth/me and backs POST/DELETE /auth/llm-credential. May be nil in
	// tests / DB-less setups: /auth/me reports no key and the endpoint 503s.
	Credentials *auth.CredentialsRepository
	// DeviceCodes approves the CLI device row inside the callback (M3). May be
	// nil in tests that never exercise the device path.
	DeviceCodes *auth.CLIDeviceCodeRepository
	// RefreshTokens mints the web session's refresh token at sign-in so the SPA
	// can stay signed in past the 24h access-token lifetime (shared table with
	// the CLI; the /auth/token/refresh endpoint is keyed by user_id, not client).
	// May be nil in tests / DB-less setups: no web refresh token is issued.
	RefreshTokens *auth.CLIRefreshTokenRepository
	FrontendURL   string
	// AllowedOrigins is the set of frontend origins a post-sign-in redirect may
	// target (the open-redirect allowlist for `next`); the configured
	// FrontendURL origin is always allowed.
	AllowedOrigins []string
	CookieSecure   bool
	CookieSameSite http.SameSite
	// Now is optional; defaults to time.Now. Tests pin it.
	Now func() time.Time
}

// NewAuthHandler builds an AuthHandler.
func NewAuthHandler(cfg AuthHandlerConfig) *AuthHandler {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &AuthHandler{
		authenticator:  cfg.Authenticator,
		tokens:         cfg.Tokens,
		state:          cfg.State,
		users:          cfg.Users,
		credentials:    cfg.Credentials,
		deviceCodes:    cfg.DeviceCodes,
		refreshTokens:  cfg.RefreshTokens,
		frontendURL:    cfg.FrontendURL,
		allowedOrigins: cfg.AllowedOrigins,
		cookieSecure:   cfg.CookieSecure,
		cookieSameSite: cfg.CookieSameSite,
		now:            now,
	}
}

// Login mints a signed CSRF state — folding the SPA return target (`next`) and
// the optional device `user_code` INTO the signed state so they survive the
// Google round-trip tamper-proof — stores it in a temporary cookie, and
// redirects the browser to Google's consent screen.
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	next := r.URL.Query().Get("next")
	userCode := auth.NormalizeUserCode(r.URL.Query().Get("user_code"))
	state, err := h.state.Issue(stateTTL, auth.StateClaims{Next: next, UserCode: userCode})
	if err != nil {
		slog.Error("auth: issue state failed", "error", err)
		http.Redirect(w, r, h.frontendURL+"/login?error=server_error", http.StatusFound)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookieName,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: h.cookieSameSite,
		MaxAge:   int(stateTTL.Seconds()),
	})
	http.Redirect(w, r, h.authenticator.AuthCodeURL(state), http.StatusFound)
}

// Callback completes the OAuth round-trip: verify state, exchange the code,
// fetch the profile, enforce the allowlist, upsert the user — then either
// approve the CLI device row (when the signed state carries a user_code) or
// mint a langner access JWT and hand it to the SPA in the URL fragment. It sets
// NO session cookie. A non-allowlisted email is bounced to the login page.
func (h *AuthHandler) Callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	stateCookie, err := r.Cookie(stateCookieName)
	stateParam := r.URL.Query().Get("state")
	// Always clear the state cookie once we've read it.
	h.clearCookie(w, stateCookieName)
	if err != nil || stateParam == "" || stateParam != stateCookie.Value {
		http.Redirect(w, r, h.frontendURL+"/login?error=invalid_state", http.StatusFound)
		return
	}
	claims, err := h.state.Verify(stateParam)
	if err != nil {
		http.Redirect(w, r, h.frontendURL+"/login?error=invalid_state", http.StatusFound)
		return
	}

	code := r.URL.Query().Get("code")
	if code == "" {
		http.Redirect(w, r, h.frontendURL+"/login?error=missing_code", http.StatusFound)
		return
	}

	token, err := h.authenticator.Exchange(ctx, code)
	if err != nil {
		slog.Error("auth: token exchange failed", "error", err)
		http.Redirect(w, r, h.frontendURL+"/login?error=exchange_failed", http.StatusFound)
		return
	}

	info, err := h.authenticator.FetchUserInfo(ctx, token)
	if err != nil {
		slog.Error("auth: fetch userinfo failed", "error", err)
		http.Redirect(w, r, h.frontendURL+"/login?error=userinfo_failed", http.StatusFound)
		return
	}

	// Sign-in is open: any Google account that completes the OAuth flow gets an
	// account (upserted below) — there is no allowlist gating who may sign in.
	user, err := h.users.Upsert(ctx, info.Sub)
	if err != nil {
		slog.Error("auth: upsert user failed", "error", err)
		http.Redirect(w, r, h.frontendURL+"/login?error=server_error", http.StatusFound)
		return
	}

	// Device approval (M3): a user_code in the signed state means this sign-in
	// is approving a CLI device. Bind the just-verified identity to the device
	// row IN THIS REQUEST — there is no session to carry it to a later POST.
	if claims.UserCode != "" {
		h.approveDevice(ctx, claims.UserCode, user.ID)
		// The frontend renders the result; the API only redirects (no HTML).
		http.Redirect(w, r, h.frontendURL+"/auth/device?result=approved", http.StatusFound)
		return
	}

	// Web sign-in: mint the short-lived access JWT and hand it to the SPA via the
	// URL fragment (never a query param — a fragment is not sent to a server).
	// The long-lived REFRESH token is set as an HttpOnly cookie instead, so it is
	// never readable by JavaScript; the SPA silently exchanges it for a new
	// access token (via /auth/token/refresh) on reload and on expiry. No session
	// cookie — the cookie carries only the refresh token.
	access, err := h.tokens.Sign(user.ID, h.now())
	if err != nil {
		slog.Error("auth: sign access token failed", "error", err)
		http.Redirect(w, r, h.frontendURL+"/login?error=server_error", http.StatusFound)
		return
	}
	if err := h.setWebRefreshCookie(ctx, w, user.ID); err != nil {
		slog.Error("auth: issue web refresh token failed", "error", err)
		http.Redirect(w, r, h.frontendURL+"/login?error=server_error", http.StatusFound)
		return
	}
	http.Redirect(w, r, h.callbackRedirect(claims.Next, access), http.StatusFound)
}

// setWebRefreshCookie mints a rolling refresh token for a web session, stores it
// hashed under a FRESH rotation family (this sign-in), and writes it as the
// HttpOnly refresh cookie. A nil refresh repo (DB-less/test setups) is a no-op,
// so web sign-in still works with an access-token-only session.
func (h *AuthHandler) setWebRefreshCookie(ctx context.Context, w http.ResponseWriter, userID int64) error {
	if h.refreshTokens == nil {
		return nil
	}
	familyID, err := auth.GenerateFamilyID()
	if err != nil {
		return err
	}
	refresh, err := auth.GenerateRefreshToken()
	if err != nil {
		return err
	}
	if _, err := h.refreshTokens.Create(ctx, userID, familyID, auth.HashSecret(refresh), h.now().Add(webRefreshTokenTTL)); err != nil {
		return err
	}
	setRefreshCookie(w, refresh, h.cookieSecure, h.cookieSameSite, webRefreshTokenTTL)
	return nil
}

// approveDevice binds the just-verified identity to a still-pending, unexpired
// device row for user_code. It is best-effort and silent: any failure (bad,
// expired, or already-consumed code) leaves the row untouched and the CLI keeps
// polling `authorization_pending` — no enumeration signal is rendered.
func (h *AuthHandler) approveDevice(ctx context.Context, userCode string, userID int64) {
	if h.deviceCodes == nil {
		return
	}
	uc := auth.NormalizeUserCode(userCode)
	row, err := h.deviceCodes.FindByUserCode(ctx, uc)
	if err != nil || row.Status != auth.DeviceStatusPending || !h.now().Before(row.ExpiresAt) {
		return
	}
	if err := h.deviceCodes.Approve(ctx, row.ID, userID, h.now()); err != nil {
		slog.Error("auth: approve device failed", "error", err)
	}
}

// callbackRedirect builds the SPA fragment-delivery URL:
// <allowed-origin>/auth/callback#access_token=<jwt>[&next=<path>]. The origin is
// allowlisted against the configured frontend origins (open-redirect guard);
// `next`'s path is preserved so the SPA can return the user where they were.
func (h *AuthHandler) callbackRedirect(next, access string) string {
	base := h.frontendOrigin()
	nextPath := "/"
	if next != "" {
		if u, err := url.Parse(next); err == nil {
			if u.Scheme != "" || u.Host != "" {
				// Absolute next: only honor it when its origin is allowlisted.
				if origin := u.Scheme + "://" + u.Host; h.originAllowed(origin) {
					base = origin
					nextPath = pathWithQuery(u)
				}
			} else if strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") {
				// Relative next path on the frontend origin.
				nextPath = next
			}
		}
	}
	frag := "access_token=" + access
	if nextPath != "" && nextPath != "/" {
		frag += "&next=" + url.QueryEscape(nextPath)
	}
	return base + "/auth/callback#" + frag
}

// pathWithQuery returns the path (+ raw query) of a parsed URL, guaranteed to
// start with "/".
func pathWithQuery(u *url.URL) string {
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

// frontendOrigin returns scheme://host of the configured frontend URL, or the
// raw frontend URL if it cannot be parsed as an origin.
func (h *AuthHandler) frontendOrigin() string {
	if u, err := url.Parse(h.frontendURL); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return h.frontendURL
}

// originAllowed reports whether origin is the configured frontend origin or one
// of the configured allowed origins. A "*" CORS wildcard is deliberately NOT
// honored for redirects (that would be an open redirect).
func (h *AuthHandler) originAllowed(origin string) bool {
	if origin == "" {
		return false
	}
	if origin == h.frontendOrigin() {
		return true
	}
	for _, o := range h.allowedOrigins {
		if o != "*" && o == origin {
			return true
		}
	}
	return false
}

// Logout is a no-op for the web: there is no server-side session to clear (the
// SPA drops its in-memory access token client-side). The CLI logs out via
// /auth/token/revoke instead.
func (h *AuthHandler) Logout(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

// meResponse is the JSON shape of /auth/me. Only the non-PII username is
// exposed — no email/name is stored or returned. It also advertises the LLM
// providers the server can build a client for (AvailableProviders, which drives
// the Settings UI) and whether the user has registered a key (HasAPIKey) plus
// which provider / model — but NEVER the key itself.
type credentialDTO struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Primary  bool   `json:"primary"`
}

type meResponse struct {
	Authenticated      bool            `json:"authenticated"`
	Username           string          `json:"username,omitempty"`
	HasAPIKey          bool            `json:"hasApiKey"`
	Credentials        []credentialDTO `json:"credentials"`
	AvailableProviders []string        `json:"availableProviders"`
	// DefaultModels is the model each provider uses when no model is saved,
	// so Settings can say which model grading actually uses.
	DefaultModels map[string]string `json:"defaultModels"`
}

// defaultModels maps every available provider to its default model.
func defaultModels() map[string]string {
	out := make(map[string]string)
	for _, p := range inference.AvailableProviders() {
		out[p] = factory.DefaultModel(p)
	}
	return out
}

// Me returns the signed-in user's username plus their LLM-credential status
// from the verified session (populated in the request context by
// AuthBearerMiddleware). It responds 401 when there is no valid bearer. The API
// key is never included — only whether one is set and under which provider/model.
func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	sess, ok := auth.SessionFromContext(r.Context())
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(meResponse{Authenticated: false, AvailableProviders: inference.AvailableProviders()})
		return
	}
	user, err := h.users.FindByID(r.Context(), sess.UserID)
	if err != nil {
		slog.Error("auth: find user for /auth/me failed", "error", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(meResponse{Authenticated: false, AvailableProviders: inference.AvailableProviders()})
		return
	}
	resp := meResponse{
		Authenticated:      true,
		Username:           user.Username,
		AvailableProviders: inference.AvailableProviders(),
		DefaultModels:      defaultModels(),
	}
	if h.credentials != nil {
		if metas, err := h.credentials.ListCredentials(r.Context(), sess.UserID); err != nil {
			slog.Error("auth: list llm credentials for /auth/me failed", "error", err)
		} else {
			resp.HasAPIKey = len(metas) > 0
			for _, m := range metas {
				resp.Credentials = append(resp.Credentials, credentialDTO{Provider: m.Provider, Model: m.Model, Primary: m.IsPrimary})
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// llmCredentialRequest is the POST body for /auth/llm-credential. Keys are
// write-only, so an already-registered provider is changed without one:
// apiKey empty with model set (even to "", the default) changes only its
// model; apiKey empty with primary=true makes it the primary.
type llmCredentialRequest struct {
	Provider string  `json:"provider"`
	APIKey   string  `json:"apiKey"`
	Model    *string `json:"model"`
	Primary  bool    `json:"primary"`
}

// LLMCredential handles POST (register/replace) and DELETE (clear) of the
// signed-in user's LLM credential. It rejects with 401 when there is no valid
// session, reading the user id from the session exactly like /auth/me. The key
// is stored encrypted at rest and never echoed back.
func (h *AuthHandler) LLMCredential(w http.ResponseWriter, r *http.Request) {
	sess, ok := auth.SessionFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if h.credentials == nil {
		http.Error(w, "credential storage unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodPost:
		var req llmCredentialRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.Provider) == "" {
			http.Error(w, "provider is required", http.StatusBadRequest)
			return
		}
		model := ""
		if req.Model != nil {
			model = strings.TrimSpace(*req.Model)
		}
		switch {
		case req.APIKey != "":
			// Register or rotate this provider's key (optionally make it primary).
			if err := h.credentials.SetCredential(r.Context(), sess.UserID, req.Provider, req.APIKey, model, req.Primary); err != nil {
				// A rejected provider / empty key is the caller's mistake (400); a
				// storage failure is ours (500). Both are logged; neither echoes the key.
				slog.Warn("auth: set llm credential failed", "error", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		case req.Model != nil:
			// Change only the model of an already-registered provider.
			if err := h.credentials.SetModel(r.Context(), sess.UserID, req.Provider, model); err != nil {
				slog.Warn("auth: set llm model failed", "error", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.Primary {
				if err := h.credentials.SetPrimaryProvider(r.Context(), sess.UserID, req.Provider); err != nil {
					slog.Warn("auth: set primary provider failed", "error", err)
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
		case req.Primary:
			// Flip the primary to an already-registered provider (no key re-entry).
			if err := h.credentials.SetPrimaryProvider(r.Context(), sess.UserID, req.Provider); err != nil {
				slog.Warn("auth: set primary provider failed", "error", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		default:
			http.Error(w, "an api key or a model is required", http.StatusBadRequest)
			return
		}
		h.invalidateCredential(sess.UserID)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		provider := strings.TrimSpace(r.URL.Query().Get("provider"))
		if provider == "" {
			http.Error(w, "provider query parameter is required", http.StatusBadRequest)
			return
		}
		if err := h.credentials.DeleteCredential(r.Context(), sess.UserID, provider); err != nil {
			slog.Error("auth: delete llm credential failed", "error", err)
			http.Error(w, "server error", http.StatusInternalServerError)
			return
		}
		h.invalidateCredential(sess.UserID)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// accountDeleteRequest is the DELETE body for /auth/account: the account's
// username, typed by the user to confirm.
type accountDeleteRequest struct {
	Username string `json:"username"`
}

// msgAccountNotDeleted is what the user sees, before the error code, when the
// account couldn't be deleted.
const msgAccountNotDeleted = "Your account wasn't deleted."

// Account handles DELETE: it deletes the signed-in user's account and
// everything they own (auth.UserRepository.DeleteAccount) once the body names
// the account's username. On success the user's refresh tokens are gone with
// the account, so the SPA signs out. A failure answers with a plain message
// and an error code (ACC-1xx), and nothing is deleted.
func (h *AuthHandler) Account(w http.ResponseWriter, r *http.Request) {
	sess, ok := auth.SessionFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	fail := func(status int, summary string, err error) {
		code := apperr.CodeOf(err)
		if code == apperr.Unknown {
			code = apperr.AccountDeleteFailed
		}
		slog.ErrorContext(r.Context(), msgAccountNotDeleted, "code", code, "error", err, "user_id", sess.UserID)
		http.Error(w, apperr.Message(summary, code), status)
	}
	if h.users == nil {
		fail(http.StatusServiceUnavailable, msgAccountNotDeleted, apperr.Errorf(apperr.AccountDeleteFailed, "no user storage"))
		return
	}
	var req accountDeleteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	user, err := h.users.FindByID(r.Context(), sess.UserID)
	if err != nil {
		fail(http.StatusInternalServerError, msgAccountNotDeleted, apperr.Errorf(apperr.AccountDeleteFailed, "find user: %w", err))
		return
	}
	if strings.TrimSpace(req.Username) != user.Username {
		fail(http.StatusBadRequest, msgAccountNotDeleted+" The username doesn't match.",
			apperr.Errorf(apperr.AccountDeleteConfirmMismatch, "typed username does not match"))
		return
	}
	if err := h.users.DeleteAccount(r.Context(), sess.UserID); err != nil {
		var published *auth.PublishedNotebooksError
		if errors.As(err, &published) {
			fail(http.StatusConflict,
				fmt.Sprintf("%s You still have notebooks published for everyone: %s.", msgAccountNotDeleted, strings.Join(published.Names, ", ")), err)
			return
		}
		fail(http.StatusInternalServerError, msgAccountNotDeleted, err)
		return
	}
	h.invalidateCredential(sess.UserID)
	slog.InfoContext(r.Context(), "account deleted", "user_id", sess.UserID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: h.cookieSameSite,
		MaxAge:   -1,
	})
}
