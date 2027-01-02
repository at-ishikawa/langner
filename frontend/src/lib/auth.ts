// Thin client for the backend's plain-HTTP auth endpoints.
//
// The access token is a bearer held in memory (see authToken.ts) and attached
// as `Authorization: Bearer <token>` to API calls; auth state is discovered via
// /auth/me. The long-lived refresh token is an HttpOnly cookie the browser
// sends automatically to the same-origin (reverse-proxied) /auth/token/*
// endpoints — JS never sees it.

import { getAccessToken, clearAccessToken } from "./authToken";
import { tryRefreshSession } from "./refresh";

export const API_BASE =
  process.env.NEXT_PUBLIC_API_BASE_URL ?? "http://localhost:8080";

// LlmCredential is one registered provider (never the key itself). primary marks
// the provider grading uses first; the other configured provider is the
// automatic rate-limit/quota fallback.
export interface LlmCredential {
  provider: string;
  model: string;
  primary: boolean;
}

export interface AuthUser {
  username: string;
  // hasApiKey gates the quiz-start banner (any provider configured);
  // credentials lists each registered provider; availableProviders drives the
  // Settings rows.
  hasApiKey: boolean;
  credentials: LlmCredential[];
  availableProviders: string[];
  // defaultModels is the model each provider grades with when no model is
  // saved, so Settings can show which model is actually used.
  defaultModels: Record<string, string>;
}

interface MeResponse {
  authenticated: boolean;
  username?: string;
  hasApiKey?: boolean;
  credentials?: LlmCredential[];
  availableProviders?: string[];
  defaultModels?: Record<string, string>;
}

// getMe returns the signed-in user, or null when unauthenticated. It restores a
// persisted session across reloads: with no in-memory access token (a fresh
// load) — or on a 401 — it attempts one silent refresh (the HttpOnly cookie
// rides along) and retries, so a reload keeps the user signed in without a
// Google round-trip. No email/name is exposed — only the auto-generated username.
export async function getMe(): Promise<AuthUser | null> {
  let token = getAccessToken();
  if (!token) {
    if (await tryRefreshSession()) token = getAccessToken();
    if (!token) return null;
  }

  const probe = (t: string): Promise<Response> =>
    fetch(`${API_BASE}/auth/me`, { headers: { Authorization: `Bearer ${t}` } });

  let res: Response;
  try {
    res = await probe(token);
    if (res.status === 401 && (await tryRefreshSession())) {
      const refreshed = getAccessToken();
      if (refreshed) res = await probe(refreshed);
    }
  } catch {
    return null;
  }
  if (!res.ok) {
    return null;
  }
  const data = (await res.json()) as MeResponse;
  if (!data.authenticated || !data.username) {
    return null;
  }
  return {
    username: data.username,
    hasApiKey: data.hasApiKey ?? false,
    credentials: data.credentials ?? [],
    availableProviders: data.availableProviders ?? [],
    defaultModels: data.defaultModels ?? {},
  };
}

async function postCredential(body: Record<string, unknown>, failMsg: string): Promise<void> {
  const token = getAccessToken();
  const res = await fetch(`${API_BASE}/auth/llm-credential`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
    },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    const text = (await res.text()).trim();
    throw new Error(text || failMsg);
  }
}

// setLlmCredential registers (or rotates) one provider's API key (+ optional
// model). The key is sent once and never read back. primary makes it the
// provider grading uses first (the other configured provider is the fallback).
export async function setLlmCredential(params: {
  provider: string;
  apiKey: string;
  model: string;
  primary?: boolean;
}): Promise<void> {
  await postCredential(params, "Failed to save API key");
}

// setLlmModel changes only the model of an already-registered provider, without
// re-entering its key (keys are write-only). An empty model means the
// provider's default.
export async function setLlmModel(provider: string, model: string): Promise<void> {
  await postCredential({ provider, model }, "Failed to save the model");
}

// setPrimaryProvider makes an already-registered provider the primary, without
// re-entering its key.
export async function setPrimaryProvider(provider: string): Promise<void> {
  await postCredential({ provider, primary: true }, "Failed to set primary provider");
}

// deleteLlmCredential removes one provider's stored credential.
export async function deleteLlmCredential(provider: string): Promise<void> {
  const token = getAccessToken();
  const res = await fetch(
    `${API_BASE}/auth/llm-credential?provider=${encodeURIComponent(provider)}`,
    {
      method: "DELETE",
      headers: token ? { Authorization: `Bearer ${token}` } : {},
    },
  );
  if (!res.ok) {
    const text = (await res.text()).trim();
    throw new Error(text || "Failed to remove API key");
  }
}

// deleteAccount deletes the signed-in account and everything it owns. The
// server checks username against the account's, so a slip can't delete it;
// a refusal (the username doesn't match, a published notebook is still
// owned) throws the server's message with its error code. On success the
// in-memory token is dropped; the refresh token went with the account.
export async function deleteAccount(username: string): Promise<void> {
  const token = getAccessToken();
  const res = await fetch(`${API_BASE}/auth/account`, {
    method: "DELETE",
    headers: {
      "Content-Type": "application/json",
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
    },
    body: JSON.stringify({ username }),
  });
  if (!res.ok) {
    const text = (await res.text()).trim();
    throw new Error(text || "Your account wasn't deleted. Try again.");
  }
  clearAccessToken();
}

// redirectToSignIn sends the browser to Google sign-in, folding the current
// location into `next` so the OAuth callback returns the user here. The path is
// SAME-ORIGIN (reverse-proxied to the backend) so the OAuth state cookie and the
// refresh cookie the callback sets are first-party to the app. When the Google
// session is still alive this round-trips with no user interaction (silent SSO).
export function redirectToSignIn(next?: string): void {
  if (typeof window === "undefined") return;
  const target = next ?? window.location.href;
  window.location.href = `/auth/google/login?next=${encodeURIComponent(target)}`;
}

// login starts the Google OAuth flow. There is no separate "sign up": Langner
// has no password store, so signing in with Google IS account creation — the
// callback upserts the user on first sign-in. One flow, one button, one page.
export function login(next?: string): void {
  redirectToSignIn(next ?? "/");
}

// logout revokes the refresh token server-side (the cookie is sent via
// credentials:"include") so a leaked copy can't be used after sign-out, drops
// the in-memory access token, and returns to /login.
export function logout(): void {
  if (typeof window !== "undefined") {
    // Fire-and-forget; keepalive lets it complete during navigation.
    void fetch("/auth/token/revoke", {
      method: "POST",
      credentials: "include",
      keepalive: true,
    }).catch(() => {});
  }
  clearAccessToken();
  if (typeof window !== "undefined") {
    window.location.href = "/login";
  }
}
