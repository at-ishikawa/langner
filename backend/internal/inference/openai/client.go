package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/avast/retry-go"
	"resty.dev/v3"
)

// DefaultBaseURL is the OpenAI Chat Completions base URL. Requests POST to
// "<baseURL>/chat/completions".
const DefaultBaseURL = "https://api.openai.com/v1"

// requestTimeout caps a SINGLE HTTP attempt (connect + send + read) so a
// provider that hangs without erroring can never block a request indefinitely —
// previously the resty client had no timeout, so a stuck grade call stalled the
// quiz card forever. It is a generous backstop (a single chat completion is
// seconds); the interactive grade path layers a tighter OVERALL deadline on top
// via its own context, which bounds the total time across retries.
const requestTimeout = 60 * time.Second

type Client struct {
	httpClient       *resty.Client
	model            string
	maxRetryAttempts uint
	// noTemperature is set once the model rejected the "temperature"
	// parameter (newer models accept only their default), so later requests
	// leave it out instead of failing again.
	noTemperature atomic.Bool
	provider      string
	// promptVersion selects the grading prompts (promptVersions); empty means
	// DefaultPromptVersion.
	promptVersion string
}

// Option customizes a Client at construction time.
type Option func(*options)

type options struct {
	baseURL       string
	timeout       time.Duration
	provider      string
	promptVersion string
}

// WithBaseURL overrides the Chat Completions base URL. This lets the same
// client target any OpenAI-compatible endpoint (e.g. Gemini's
// OpenAI-compatibility layer) while reusing the identical request/response
// schema, prompts, and parsing. Defaults to DefaultBaseURL when unset.
func WithBaseURL(baseURL string) Option {
	return func(o *options) {
		if baseURL != "" {
			o.baseURL = baseURL
		}
	}
}

// WithTimeout overrides the per-attempt HTTP timeout (default requestTimeout).
// Mainly for tests that need a short deadline to exercise the hang guard.
func WithTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.timeout = d
		}
	}
}

func NewClient(apiKey, model string, retryAttempts uint, opts ...Option) *Client {
	cfg := options{baseURL: DefaultBaseURL, timeout: requestTimeout, provider: inference.ProviderOpenAI, promptVersion: DefaultPromptVersion}
	for _, opt := range opts {
		opt(&cfg)
	}

	client := resty.New()
	client.SetBaseURL(cfg.baseURL)
	client.SetTimeout(cfg.timeout)
	client.SetHeader("Authorization", "Bearer "+apiKey)
	client.SetHeader("Content-Type", "application/json")

	return &Client{
		httpClient:       client,
		model:            model,
		maxRetryAttempts: retryAttempts,
		provider:         cfg.provider,
		promptVersion:    cfg.promptVersion,
	}
}

func (client *Client) Close() error {
	return client.httpClient.Close()
}

// GetModel returns the model name configured for this client
func (client *Client) GetModel() string {
	return client.model
}

// GraderInfo reports the provider, model and prompt version this client grades
// with; it implements inference.GraderDescriber.
func (client *Client) GraderInfo() inference.GraderInfo {
	return inference.GraderInfo{Provider: client.provider, Model: client.model, PromptVersion: client.versionName()}
}

// versionName is the client's prompt version, DefaultPromptVersion when unset.
func (client *Client) versionName() string {
	if client.promptVersion == "" {
		return DefaultPromptVersion
	}
	return client.promptVersion
}

// gradingPrompts returns the prompts of the client's version (validated by
// WithPromptVersion).
func (client *Client) gradingPrompts() gradingPrompts {
	return promptVersions[client.versionName()]
}

// BaseURL returns the Chat Completions base URL the client is configured with.
func (client *Client) BaseURL() string {
	return client.httpClient.BaseURL()
}

type ChatCompletionRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float32   `json:"temperature,omitempty"`
}

type Message struct {
	Role    Role   `json:"role"`
	Content string `json:"content"`
}

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

const lookupWordSystemPrompt = `You are a dictionary API. Given a word or expression and optional context, return a JSON array of definitions.

Each definition object must have:
- "part_of_speech": e.g. "noun", "verb", "adjective", "idiom", "phrasal verb"
- "definition": clear, concise definition
- "pronunciation": IPA pronunciation string (e.g. "/ˈwɜːrd/"), omit if uncertain
- "examples": array of 1-2 example sentences using the word
- "synonyms": array of synonyms (up to 5), empty array if none
- "antonyms": array of antonyms (up to 3), empty array if none
- "origin": brief etymology or origin note, omit if uncertain

Return multiple definitions if the word has multiple senses or parts of speech.
If context is provided, rank the most contextually relevant definition first.
Return ONLY valid JSON. No text outside the JSON array.

Example output format:
[
  {
    "part_of_speech": "noun",
    "definition": "a brief, comprehensive summary",
    "pronunciation": "/ˈsɪnəpsɪs/",
    "examples": ["She gave a synopsis of the film.", "The synopsis covered the main plot points."],
    "synonyms": ["summary", "outline", "overview"],
    "antonyms": [],
    "origin": "from Greek synopsisthai, meaning 'to see together'"
  }
]`

type ChatCompletionResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

type Choice struct {
	Index        int           `json:"index"`
	Message      ChoiceMessage `json:"message"`
	FinishReason string        `json:"finish_reason"`
}

type ChoiceMessage struct {
	Role    Role   `json:"role"`
	Content string `json:"content"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// errorResponse is the shape OpenAI returns on a non-2xx response. The code /
// type fields identify permanent failures (insufficient_quota, invalid_api_key)
// so they can be surfaced as actionable errors and NOT retried.
type errorResponse struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

// providerError builds a typed *inference.ProviderError from a non-2xx
// response, parsing OpenAI's JSON error.code/type when present. The typed error
// lets grade handlers map quota / invalid-key failures to actionable messages
// instead of an opaque internal error, and lets isRetryableError skip retrying
// permanent failures.
func providerError(statusCode int, body string) *inference.ProviderError {
	pe := &inference.ProviderError{Provider: "openai", StatusCode: statusCode, Message: body}
	var parsed errorResponse
	if err := json.Unmarshal([]byte(body), &parsed); err == nil {
		if parsed.Error.Code != "" {
			pe.Code = parsed.Error.Code
		} else if parsed.Error.Type != "" {
			pe.Code = parsed.Error.Type
		}
		if parsed.Error.Message != "" {
			pe.Message = parsed.Error.Message
		}
	}
	return pe
}

// postChat sends a chat completion. Newer models reject any "temperature" other
// than their default with a 400 naming the parameter; when that happens the
// request is sent once more without it, and the client leaves it out from then
// on.
func (client *Client) postChat(ctx context.Context, body ChatCompletionRequest) (*resty.Response, error) {
	if client.noTemperature.Load() {
		body.Temperature = 0
	}
	response, err := client.httpClient.R().
		SetContext(ctx).
		SetBody(body).
		SetResult(&ChatCompletionResponse{}).
		Post("/chat/completions")
	if err != nil || body.Temperature == 0 || !rejectsTemperature(response) {
		return response, err
	}
	client.noTemperature.Store(true)
	body.Temperature = 0
	return client.httpClient.R().
		SetContext(ctx).
		SetBody(body).
		SetResult(&ChatCompletionResponse{}).
		Post("/chat/completions")
}

// rejectsTemperature reports whether a response is the provider refusing the
// "temperature" parameter: a 400 whose error names it.
func rejectsTemperature(response *resty.Response) bool {
	if response.StatusCode() != http.StatusBadRequest {
		return false
	}
	pe := providerError(response.StatusCode(), response.String())
	return strings.Contains(strings.ToLower(pe.Message), "temperature")
}

// isRetryableError determines if an error should trigger a retry
func isRetryableError(err error) bool {
	if err == nil {
		return false
	}

	// Permanent provider failures must NOT be retried: an out-of-credits quota
	// error or an invalid API key will fail identically on every attempt, so
	// retrying only delays the actionable error the user needs to see.
	var pe *inference.ProviderError
	if errors.As(err, &pe) {
		if pe.IsQuota() || pe.IsInvalidKey() {
			return false
		}
		// Retry transient provider failures: 5xx server errors and 429 rate
		// limits (a 429 that is NOT insufficient_quota is a transient rate
		// limit, worth a retry with backoff).
		return pe.StatusCode >= 500 || pe.StatusCode == 429
	}

	// Retry on JSON parsing errors as they might be due to incomplete responses
	errStr := err.Error()
	// A truncated/incomplete response ("unexpected end of JSON input") can
	// succeed on a re-request, so it is worth retrying. Other JSON parse
	// failures are NOT fixed by re-asking the same prompt and would only burn
	// provider quota (amplifying 429s), so they are not retried — extractJSON
	// already strips markdown code fences before unmarshalling.
	if strings.Contains(errStr, "unexpected end of JSON input") {
		return true
	}

	// Retry on network-related errors
	if strings.Contains(errStr, "connection refused") || strings.Contains(errStr, "i/o timeout") {
		return true
	}

	return false
}

// extractJSON returns the JSON payload embedded in an LLM response. Models
// (notably Gemini via its OpenAI-compatibility layer) often wrap JSON in a
// markdown code fence (```json … ``` or a bare ``` … ```) and may add
// leading/trailing prose, which makes a naive json.Unmarshal fail with
// "invalid character '`'". This strips such wrapping so parsing succeeds on
// the first try. It is defensive: if no better candidate is found the input
// is returned unchanged (a clean JSON body passes through untouched).
func extractJSON(s string) string {
	out := strings.TrimSpace(s)

	// Prefer the contents of a fenced code block if one is present.
	if start := strings.Index(out, "```"); start != -1 {
		rest := out[start+len("```"):]
		// Drop an optional language tag on the opening fence line (e.g. "json").
		if nl := strings.IndexByte(rest, '\n'); nl != -1 {
			if firstLine := strings.TrimSpace(rest[:nl]); !strings.ContainsAny(firstLine, "{[") {
				rest = rest[nl+1:]
			}
		}
		if end := strings.Index(rest, "```"); end != -1 {
			rest = rest[:end]
		}
		out = strings.TrimSpace(rest)
	}

	// Slice from the first opening bracket to the matching last closing one so
	// any surrounding prose is dropped.
	begin := strings.IndexAny(out, "{[")
	if begin == -1 {
		return out
	}
	closing := byte('}')
	if out[begin] == '[' {
		closing = ']'
	}
	if end := strings.LastIndexByte(out, closing); end > begin {
		return out[begin : end+1]
	}
	return out
}

// AnswerMeanings implements the inference.Client interface
func (client *Client) AnswerMeanings(
	ctx context.Context,
	params inference.AnswerMeaningsRequest,
) (inference.AnswerMeaningsResponse, error) {
	var result inference.AnswerMeaningsResponse
	if err := retry.Do(
		func() error {
			response, err := client.answerMeanings(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.AnswerMeaningsResponse{}, err
	}
	return result, nil
}

func (client *Client) getRequestBody(args inference.AnswerMeaningsRequest) (ChatCompletionRequest, error) {
	// Build messages: system prompt + few-shot examples + actual request
	messages := []Message{
		{
			Role:    RoleSystem,
			Content: client.gradingPrompts().meaningSystem,
		},
	}

	// Add few-shot examples
	for _, example := range client.gradingPrompts().meaningExamples {
		// Marshal user request to JSON
		userJSON, err := json.Marshal(example.userRequest)
		if err != nil {
			return ChatCompletionRequest{}, fmt.Errorf("failed to marshal example user request: %w", err)
		}

		// Marshal assistant answer to JSON
		assistantJSON, err := json.Marshal(example.assistantAnswer)
		if err != nil {
			return ChatCompletionRequest{}, fmt.Errorf("failed to marshal example assistant answer: %w", err)
		}

		messages = append(messages,
			Message{
				Role:    RoleUser,
				Content: string(userJSON),
			},
			Message{
				Role:    RoleAssistant,
				Content: string(assistantJSON),
			},
		)
	}

	// Add actual user request
	// Build user message with all expressions
	userContent := bytes.NewBuffer(nil)
	if err := json.NewEncoder(userContent).Encode(args.Expressions); err != nil {
		return ChatCompletionRequest{}, fmt.Errorf("failed to marshal expressions: %w", err)
	}
	messages = append(messages, Message{
		Role:    RoleUser,
		Content: userContent.String(),
	})

	body := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.3,
		Messages:    messages,
	}

	return body, nil
}

// answerMeanings validates multiple expressions, each with multiple contexts
func (client *Client) answerMeanings(
	ctx context.Context,
	args inference.AnswerMeaningsRequest,
) (inference.AnswerMeaningsResponse, error) {
	if len(args.Expressions) == 0 {
		return inference.AnswerMeaningsResponse{}, nil
	}

	requestBody, err := client.getRequestBody(args)
	if err != nil {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("getRequestBody > %w", err)
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.AnswerMeaningsResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}
	slog.Default().Debug("openai response content",
		"request", requestBody,
		"response", responseBody,
	)

	var raw []rawAnswerMeaning
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&raw); err != nil {
		slog.Default().Error("Failed to parse OpenAI response as JSON",
			"request", requestBody,
			"expressionCount", len(args.Expressions),
			"error", err)
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}
	decoded, err := normalizeAnswerMeanings(raw)
	if err != nil {
		// Logged with the raw reply so a model that answers in a new shape can
		// be seen and supported, instead of every answer silently counting as
		// wrong.
		slog.Default().Warn("meaning grader reply has no verdict",
			"model", client.model, "error", err, "response", content)
		return inference.AnswerMeaningsResponse{}, fmt.Errorf("meaning grades %q: %w: %w", content, err, inference.ErrMalformedResponse)
	}
	return inference.AnswerMeaningsResponse{Answers: decoded}, nil
}

// rawAnswerMeaning is one graded expression as a model returns it. The prompt
// asks for {"expression", "meaning", "answers": [{"correct", "reason",
// "quality", "context"}, ...]}, but some models put the verdict straight on
// the expression or send "answers" as a single object; normalizeAnswerMeanings
// accepts those shapes.
type rawAnswerMeaning struct {
	Expression string          `json:"expression"`
	Meaning    string          `json:"meaning"`
	Answers    json.RawMessage `json:"answers"`
	rawVerdict
}

// rawVerdict is one verdict; Correct is a pointer so a missing verdict is
// told apart from false.
type rawVerdict struct {
	Correct *bool  `json:"correct"`
	Context string `json:"context"`
	Reason  string `json:"reason"`
	Quality int    `json:"quality"`
}

// normalizeAnswerMeanings turns the model's reply into AnswerMeanings with at
// least one verdict each. An expression with no verdict anywhere — no
// "answers" and no top-level "correct" — is an error: it must never be graded
// as a silent "incorrect".
func normalizeAnswerMeanings(raw []rawAnswerMeaning) ([]inference.AnswerMeaning, error) {
	out := make([]inference.AnswerMeaning, len(raw))
	for i, r := range raw {
		var verdicts []rawVerdict
		if a := bytes.TrimSpace(r.Answers); len(a) > 0 && !bytes.Equal(a, []byte("null")) {
			if a[0] == '{' {
				var one rawVerdict
				if err := json.Unmarshal(a, &one); err != nil {
					return nil, fmt.Errorf("expression %q: answers: %w", r.Expression, err)
				}
				verdicts = []rawVerdict{one}
			} else if err := json.Unmarshal(a, &verdicts); err != nil {
				return nil, fmt.Errorf("expression %q: answers: %w", r.Expression, err)
			}
		}
		if len(verdicts) == 0 && r.Correct != nil {
			verdicts = []rawVerdict{r.rawVerdict}
		}
		if len(verdicts) == 0 {
			return nil, fmt.Errorf("expression %q has no verdict", r.Expression)
		}
		out[i] = inference.AnswerMeaning{Expression: r.Expression, Meaning: r.Meaning}
		for _, v := range verdicts {
			if v.Correct == nil {
				return nil, fmt.Errorf("expression %q has an answer without \"correct\"", r.Expression)
			}
			out[i].AnswersForContext = append(out[i].AnswersForContext, inference.AnswersForContext{
				Correct: *v.Correct, Context: v.Context, Reason: v.Reason, Quality: v.Quality,
			})
		}
	}
	return out, nil
}

// LookupWord looks up a word and returns structured dictionary-style definitions.
func (client *Client) LookupWord(
	ctx context.Context,
	params inference.LookupWordRequest,
) (inference.LookupWordResponse, error) {
	var result inference.LookupWordResponse
	if err := retry.Do(
		func() error {
			response, err := client.lookupWord(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.LookupWordResponse{}, err
	}
	return result, nil
}

func (client *Client) lookupWord(
	ctx context.Context,
	params inference.LookupWordRequest,
) (inference.LookupWordResponse, error) {
	contextLine := ""
	if params.Context != "" {
		contextLine = fmt.Sprintf("\nContext: %s", params.Context)
	}
	userMessage := fmt.Sprintf("Word: %s%s", params.Word, contextLine)

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.2,
		Messages: []Message{
			{Role: RoleSystem, Content: lookupWordSystemPrompt},
			{Role: RoleUser, Content: userMessage},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.LookupWordResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.LookupWordResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.LookupWordResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.LookupWordResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("lookupWord response", "word", params.Word, "response", content)

	var defs []inference.LookupWordDefinition
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&defs); err != nil {
		return inference.LookupWordResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}
	return inference.LookupWordResponse{Definitions: defs}, nil
}

// ValidateWordForm validates if the user's answer matches the expected word
func (client *Client) ValidateWordForm(
	ctx context.Context,
	params inference.ValidateWordFormRequest,
) (inference.ValidateWordFormResponse, error) {
	var result inference.ValidateWordFormResponse
	if err := retry.Do(
		func() error {
			response, err := client.validateWordForm(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.ValidateWordFormResponse{}, err
	}
	return result, nil
}

func (client *Client) validateWordForm(
	ctx context.Context,
	params inference.ValidateWordFormRequest,
) (inference.ValidateWordFormResponse, error) {

	contextInfo := ""
	if params.Context != "" {
		contextInfo = fmt.Sprintf("\nContext sentence: %s", params.Context)
	}

	responseTimeInfo := ""
	if params.ResponseTimeMs > 0 {
		responseTimeInfo = fmt.Sprintf("\nResponse time: %dms", params.ResponseTimeMs)
	}

	acceptedInfo := ""
	if len(params.AcceptedForms) > 0 {
		acceptedInfo = fmt.Sprintf("\nAlso accepted (forms used on this card): %s", strings.Join(params.AcceptedForms, "; "))
	}

	userMessage := fmt.Sprintf(`Expected word: %s%s
Meaning shown: %s%s%s
User's answer: %s

Classify this answer.`, params.Expected, acceptedInfo, params.Meaning, contextInfo, responseTimeInfo, params.UserAnswer)

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: client.gradingPrompts().reverseSystem},
			{Role: RoleUser, Content: userMessage},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.ValidateWordFormResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("validateWordForm response",
		"request", requestBody,
		"response", content,
	)

	var decoded inference.ValidateWordFormResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return inference.ValidateWordFormResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}

	return decoded, nil
}

// ValidateWordFormBatch classifies several reverse-quiz answers with ONE model
// request instead of one call per answer. It reuses the exact classification
// rules of the single-answer path, and instructs the model to return a JSON
// ARRAY with one result per input item, each echoing that item's "index". The
// caller maps results back by Index (NOT by position), so a model that reorders
// the array still grades every answer against its own word. This is the fix for
// the batch-submit 429 burst: a 10-answer submit now makes one request, not ten.
func (client *Client) ValidateWordFormBatch(
	ctx context.Context,
	params []inference.ValidateWordFormRequest,
) ([]inference.ValidateWordFormResponse, error) {
	if len(params) == 0 {
		return nil, nil
	}
	// Only the HTTP request is retried (transport errors: network / 5xx / 429).
	// Parsing and the length check run AFTER retry so a malformed / wrong-length
	// batch is reported as inference.ErrMalformedResponse directly — not buried
	// inside the retry library's error wrapper, which does not preserve
	// errors.Is — so the caller can reliably fall back to per-item grading.
	// Re-asking the same big prompt would not fix a bad shape anyway; the smaller
	// per-item prompts are the proven path.
	var content string
	if err := retry.Do(
		func() error {
			c, err := client.validateWordFormBatch(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			content = c
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
	); err != nil {
		return nil, err
	}

	var decoded []inference.ValidateWordFormResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("parse batch response %q: %w", content, inference.ErrMalformedResponse)
	}
	if len(decoded) != len(params) {
		return nil, fmt.Errorf("batch response length %d != request %d: %w", len(decoded), len(params), inference.ErrMalformedResponse)
	}
	return decoded, nil
}

// validateWordFormBatchItem is one entry in the JSON array sent to the model.
// It mirrors ValidateWordFormRequest but carries an explicit index so the model
// is anchored to return results in the same order.
type validateWordFormBatchItem struct {
	Index          int      `json:"index"`
	Expected       string   `json:"expected"`
	AcceptedForms  []string `json:"accepted_forms,omitempty"`
	Meaning        string   `json:"meaning"`
	Context        string   `json:"context,omitempty"`
	ResponseTimeMs int64    `json:"response_time_ms,omitempty"`
	UserAnswer     string   `json:"user_answer"`
}

// validateWordFormBatch issues the single batched grading request and returns
// the raw model content. Parsing and the length check are done by the caller
// (ValidateWordFormBatch) so they are not retried.
func (client *Client) validateWordFormBatch(
	ctx context.Context,
	params []inference.ValidateWordFormRequest,
) (string, error) {

	items := make([]validateWordFormBatchItem, len(params))
	for i, p := range params {
		items[i] = validateWordFormBatchItem{
			Index:          i,
			Expected:       p.Expected,
			AcceptedForms:  p.AcceptedForms,
			Meaning:        p.Meaning,
			Context:        p.Context,
			ResponseTimeMs: p.ResponseTimeMs,
			UserAnswer:     p.UserAnswer,
		}
	}
	userJSON, err := json.Marshal(items)
	if err != nil {
		return "", fmt.Errorf("marshal batch items: %w", err)
	}

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: client.gradingPrompts().reverseBatchSystem},
			{Role: RoleUser, Content: string(userJSON)},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return "", fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return "", fmt.Errorf("response error %d: %s", response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return "", fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return "", fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("validateWordFormBatch response",
		"count", len(params),
		"response", content,
	)
	return content, nil
}

func (client *Client) GradeCorrection(
	ctx context.Context,
	params inference.GradeCorrectionRequest,
) (inference.GradeCorrectionResponse, error) {
	var result inference.GradeCorrectionResponse
	if err := retry.Do(
		func() error {
			response, err := client.gradeCorrection(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			result = response
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.GradeCorrectionResponse{}, err
	}
	return result, nil
}

func (client *Client) gradeCorrection(
	ctx context.Context,
	params inference.GradeCorrectionRequest,
) (inference.GradeCorrectionResponse, error) {
	systemPrompt := `You are a grammar quiz grader.

The user was shown a sentence containing a grammar mistake and asked to correct it.
Their answer may be just the corrected phrase or the whole rewritten sentence.

GRADING RULES:
- Mark "correct": true when the user's answer fixes the specific mistake, i.e. it no
  longer contains the error and applies the same correction as the reference (or an
  equally valid alternative). Ignore differences in casing, surrounding words, and
  trailing punctuation. Accept the corrected phrase alone or inside a full sentence.
- Mark "correct": false when the answer still contains the original mistake, introduces
  a new grammatical error, or does not address the mistake.
- Do NOT require an exact string match with the reference correction; accept any answer
  that is grammatically correct and resolves the same mistake.

QUALITY ASSESSMENT (1-5):
- If incorrect: quality = 1
- If correct, judge response time: fast = 5, normal = 4, slow = 3.

REASON:
- When incorrect, write ONE short sentence addressed to the learner ("you") that
  names exactly what in THEIR answer is still wrong and how to fix it — cite the
  specific words. Do NOT merely restate the reference correction. If their answer
  fixed part of the mistake, say what's still left. Focus on grammar; don't fault
  a proper-noun spelling unless that is the whole point.
  Example: "You still wrote 'goed'; the past tense of 'go' is 'went'."
- When correct, a brief confirmation.

OUTPUT FORMAT (JSON only):
{
  "correct": true | false,
  "reason": "<brief explanation>",
  "quality": <1-5>
}

Do NOT include any text outside the JSON.`

	noteInfo := ""
	if params.Note != "" {
		noteInfo = fmt.Sprintf("\nGrammar note: %s", params.Note)
	}
	responseTimeInfo := ""
	if params.ResponseTimeMs > 0 {
		responseTimeInfo = fmt.Sprintf("\nResponse time: %dms", params.ResponseTimeMs)
	}

	userMessage := fmt.Sprintf(`Sentence: %s
Incorrect part: %s
Reference correction: %s%s%s
User's answer: %s

Grade this correction.`, params.Sentence, params.Incorrect, params.Correct, noteInfo, responseTimeInfo, params.UserAnswer)

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: systemPrompt},
			{Role: RoleUser, Content: userMessage},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return inference.GradeCorrectionResponse{}, providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("empty response body or choices: %s", response.String())
	}

	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("gradeCorrection response",
		"request", requestBody,
		"response", content,
	)

	var decoded inference.GradeCorrectionResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return inference.GradeCorrectionResponse{}, fmt.Errorf("json.Unmarshal(%s) > %w", content, err)
	}

	return decoded, nil
}

// GradeSentences grades a batch of Word → Sentence answers with ONE model
// request. Like ValidateWordFormBatch, only the HTTP request is retried;
// parsing and the index check run after it, so a malformed batch is reported
// as inference.ErrMalformedResponse. The results come back in input order:
// each one is placed by the index the model echoed, and every input index must
// appear exactly once.
func (client *Client) GradeSentences(
	ctx context.Context,
	params []inference.GradeSentenceRequest,
) ([]inference.GradeSentenceResponse, error) {
	if len(params) == 0 {
		return nil, nil
	}
	var content string
	if err := retry.Do(
		func() error {
			c, err := client.gradeSentences(ctx, params)
			if err != nil {
				if !isRetryableError(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			content = c
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(client.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return nil, err
	}

	var decoded []inference.GradeSentenceResponse
	if err := json.NewDecoder(strings.NewReader(extractJSON(content))).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("parse sentence grades %q: %w", content, inference.ErrMalformedResponse)
	}
	return orderSentenceGrades(decoded, len(params))
}

// orderSentenceGrades returns decoded in input order (by each result's Index),
// or ErrMalformedResponse when the indices don't cover 0..n-1 exactly once.
func orderSentenceGrades(decoded []inference.GradeSentenceResponse, n int) ([]inference.GradeSentenceResponse, error) {
	if len(decoded) != n {
		return nil, fmt.Errorf("sentence grades length %d != request %d: %w", len(decoded), n, inference.ErrMalformedResponse)
	}
	ordered := make([]inference.GradeSentenceResponse, n)
	seen := make([]bool, n)
	for _, d := range decoded {
		if d.Index < 0 || d.Index >= n || seen[d.Index] {
			return nil, fmt.Errorf("sentence grade index %d is out of range or repeated for %d items: %w", d.Index, n, inference.ErrMalformedResponse)
		}
		seen[d.Index] = true
		ordered[d.Index] = d
	}
	return ordered, nil
}

// gradeSentenceItem is one entry of the JSON array sent to the model.
type gradeSentenceItem struct {
	Index          int    `json:"index"`
	Word           string `json:"word"`
	Meaning        string `json:"meaning"`
	ResponseTimeMs int64  `json:"response_time_ms,omitempty"`
	Sentence       string `json:"sentence"`
}

// gradeSentences issues the batched grading request and returns the raw model
// content; GradeSentences parses it.
func (client *Client) gradeSentences(
	ctx context.Context,
	params []inference.GradeSentenceRequest,
) (string, error) {
	items := make([]gradeSentenceItem, len(params))
	for i, p := range params {
		items[i] = gradeSentenceItem{
			Index:          i,
			Word:           p.Word,
			Meaning:        p.Meaning,
			ResponseTimeMs: p.ResponseTimeMs,
			Sentence:       p.Sentence,
		}
	}
	userJSON, err := json.Marshal(items)
	if err != nil {
		return "", fmt.Errorf("marshal sentence items: %w", err)
	}

	requestBody := ChatCompletionRequest{
		Model:       client.model,
		Temperature: 0.1,
		Messages: []Message{
			{Role: RoleSystem, Content: client.gradingPrompts().sentenceSystem},
			{Role: RoleUser, Content: string(userJSON)},
		},
	}

	response, err := client.postChat(ctx, requestBody)
	if err != nil {
		return "", fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return "", providerError(response.StatusCode(), response.String())
	}

	responseBody := response.Result().(*ChatCompletionResponse)
	if responseBody == nil || len(responseBody.Choices) == 0 {
		return "", fmt.Errorf("empty response body or choices: %s", response.String())
	}
	content := responseBody.Choices[0].Message.Content
	if content == "" {
		return "", fmt.Errorf("empty response content: %s", response.String())
	}

	slog.Default().Debug("gradeSentences response",
		"count", len(params),
		"response", content,
	)
	return content, nil
}
