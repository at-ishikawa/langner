package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"resty.dev/v3"
)

// TestClient_ProviderError_QuotaNotRetried drives a real HTTP round-trip
// against an httptest server that returns a 429 insufficient_quota body — the
// reported production failure. It proves two things end to end:
//   - the client returns a typed *inference.ProviderError carrying the HTTP
//     status (429) and the provider error code ("insufficient_quota"), so grade
//     handlers can map it to an actionable message instead of an opaque internal
//     error; and
//   - a permanent quota failure is NOT retried: with maxRetryAttempts=3 the
//     server is hit exactly once (a quota error fails identically every attempt,
//     so burning 4 calls only delays the actionable error).
func TestClient_ProviderError_QuotaNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`))
	}))
	defer server.Close()

	client := &Client{
		httpClient:       resty.New().SetBaseURL(server.URL),
		model:            "gpt-4",
		maxRetryAttempts: 3, // would allow up to 4 attempts if it were retryable
	}

	_, err := client.AnswerMeanings(context.Background(), inference.AnswerMeaningsRequest{
		Expressions: []inference.Expression{{Expression: "break the ice", Meaning: "to ease tension"}},
	})
	require.Error(t, err)

	var pe *inference.ProviderError
	require.True(t, errors.As(err, &pe), "error must unwrap to a typed *inference.ProviderError")
	assert.Equal(t, "openai", pe.Provider)
	assert.Equal(t, http.StatusTooManyRequests, pe.StatusCode)
	assert.Equal(t, "insufficient_quota", pe.Code)
	assert.True(t, pe.IsQuota(), "insufficient_quota must classify as a quota failure")
	assert.Equal(t, int32(1), calls.Load(), "a permanent quota failure must NOT be retried")
}

// TestClient_ProviderError_InvalidKeyNotRetried proves a 401 invalid_api_key is
// typed and not retried either.
func TestClient_ProviderError_InvalidKeyNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`))
	}))
	defer server.Close()

	client := &Client{
		httpClient:       resty.New().SetBaseURL(server.URL),
		model:            "gpt-4",
		maxRetryAttempts: 3,
	}

	_, err := client.ValidateWordForm(context.Background(), inference.ValidateWordFormRequest{
		Expected: "run", UserAnswer: "ran", Meaning: "to move quickly",
	})
	require.Error(t, err)

	var pe *inference.ProviderError
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, http.StatusUnauthorized, pe.StatusCode)
	assert.Equal(t, "invalid_api_key", pe.Code)
	assert.True(t, pe.IsInvalidKey())
	assert.Equal(t, int32(1), calls.Load(), "an invalid-key failure must NOT be retried")
}

// TestClient_RequestTimeout proves the per-attempt HTTP timeout actually fires.
// A provider that stalls past the deadline must surface an error promptly rather
// than hang the caller forever — the pre-fix client had no timeout, so a stuck
// grade call blocked the quiz/relearn card indefinitely.
func TestClient_RequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second) // far longer than the client's timeout below
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// retryAttempts=0 → a single attempt, so the timeout is not compounded by retries.
	client := NewClient("sk-test", "gpt-4", 0, WithBaseURL(server.URL), WithTimeout(100*time.Millisecond))

	start := time.Now()
	_, err := client.ValidateWordForm(context.Background(), inference.ValidateWordFormRequest{
		Expected: "run", UserAnswer: "ran", Meaning: "to move quickly",
	})
	elapsed := time.Since(start)

	require.Error(t, err, "a stalled provider must surface an error, not hang")
	assert.Less(t, elapsed, 1500*time.Millisecond, "the call must abort near the 100ms timeout, well before the 2s server delay")
}

func uintPtr(v uint) *uint { return &v }

// TestClient_RateLimit_ZeroRetries_SingleCall proves the retry COUNT is honored
// for a TRANSIENT 429 rate limit (non-quota): with maxRetryAttempts=0 the client
// issues exactly ONE upstream call and returns immediately. This is what lets the
// fallback factory build a two-provider primary with 0 retries so a rate-limit
// fails over to the secondary without first hammering the rate-limited provider.
// (Contrast: TestIsRetryableError confirms a transient 429 IS retried when retries
// are allowed — the single-provider behavior we keep.)
func TestClient_RateLimit_ZeroRetries_SingleCall(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"Rate limit reached","type":"rate_limit_exceeded","code":"rate_limit_exceeded"}}`))
	}))
	defer server.Close()

	client := &Client{
		httpClient:       resty.New().SetBaseURL(server.URL),
		model:            "gpt-4",
		maxRetryAttempts: 0, // immediate-failover primary: no internal retries
	}

	_, err := client.AnswerMeanings(context.Background(), inference.AnswerMeaningsRequest{
		Expressions: []inference.Expression{{Expression: "break the ice", Meaning: "to ease tension"}},
	})
	require.Error(t, err)
	var pe *inference.ProviderError
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, http.StatusTooManyRequests, pe.StatusCode)
	assert.Equal(t, int32(1), calls.Load(), "with 0 retries a transient 429 must be a single call (immediate failover)")
}

func TestIsRetryableError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			// A plain malformed-JSON parse error is NOT retried: re-asking the
			// same prompt rarely helps and only burns provider quota (which
			// amplifies 429s). extractJSON already strips markdown fences.
			name: "json unmarshal error - not retryable",
			err:  errors.New("json.Unmarshal failed"),
			want: false,
		},
		{
			// A truncated/incomplete response can succeed on a re-request.
			name: "unexpected end of JSON input",
			err:  errors.New("unexpected end of JSON input"),
			want: true,
		},
		{
			name: "connection refused",
			err:  errors.New("connection refused"),
			want: true,
		},
		{
			name: "i/o timeout",
			err:  errors.New("i/o timeout"),
			want: true,
		},
		{
			name: "server error 500 (typed) - retryable",
			err:  &inference.ProviderError{Provider: "openai", StatusCode: 500},
			want: true,
		},
		{
			name: "server error 503 (typed) - retryable",
			err:  &inference.ProviderError{Provider: "openai", StatusCode: 503},
			want: true,
		},
		{
			name: "rate limiting 429 (typed, transient) - retryable",
			err:  &inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "rate_limit_exceeded"},
			want: true,
		},
		{
			name: "quota 429 insufficient_quota (typed, permanent) - NOT retryable",
			err:  &inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota"},
			want: false,
		},
		{
			name: "invalid api key 401 (typed, permanent) - NOT retryable",
			err:  &inference.ProviderError{Provider: "openai", StatusCode: 401, Code: "invalid_api_key"},
			want: false,
		},
		{
			name: "wrapped quota provider error - NOT retryable",
			err:  fmt.Errorf("failed to grade answer: %w", &inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota"}),
			want: false,
		},
		{
			name: "client error 400 (typed) - not retryable",
			err:  &inference.ProviderError{Provider: "openai", StatusCode: 400},
			want: false,
		},
		{
			name: "generic error - not retryable",
			err:  errors.New("something went wrong"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isRetryableError(tt.err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestExtractJSON(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "already clean object",
			in:   `{"classification":"synonym","reason":"close enough","quality":4}`,
			want: `{"classification":"synonym","reason":"close enough","quality":4}`,
		},
		{
			// The exact shape from the reported bug: a ```json fence that made
			// a naive json.Unmarshal fail with "invalid character '`'".
			name: "json fenced object",
			in:   "```json\n{ \"classification\": \"synonym\", \"reason\": \"means the same as break the ice\", \"quality\": 4 }\n```",
			want: `{ "classification": "synonym", "reason": "means the same as break the ice", "quality": 4 }`,
		},
		{
			name: "bare fenced object",
			in:   "```\n{ \"classification\": \"wrong\", \"reason\": \"unrelated\", \"quality\": 1 }\n```",
			want: `{ "classification": "wrong", "reason": "unrelated", "quality": 1 }`,
		},
		{
			name: "prose then object",
			in:   "Here is the grade:\n{\"classification\":\"correct\",\"reason\":\"exact match\",\"quality\":5}\nHope that helps!",
			want: `{"classification":"correct","reason":"exact match","quality":5}`,
		},
		{
			name: "json fenced array",
			in:   "```json\n[{\"expression\":\"lose one's temper\",\"is_expression_input\":true}]\n```",
			want: `[{"expression":"lose one's temper","is_expression_input":true}]`,
		},
		{
			name: "leading and trailing whitespace",
			in:   "  \n  {\"quality\":3}  \n ",
			want: `{"quality":3}`,
		},
		{
			name: "no json returns input trimmed",
			in:   "  sorry, I cannot help  ",
			want: "sorry, I cannot help",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractJSON(tt.in)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestExtractJSON_UnmarshalsGrade proves the fence-stripping output actually
// unmarshals into the grade struct — i.e. it directly reproduces the reported
// "invalid character '`'" failure and shows the fix resolves it.
func TestExtractJSON_UnmarshalsGrade(t *testing.T) {
	fenced := "```json\n{ \"classification\": \"synonym\", \"reason\": \"means the same as break the ice\", \"quality\": 4 }\n```"

	// Without extractJSON the fenced content fails to parse.
	var bad inference.GradeCorrectionResponse
	require.Error(t, json.Unmarshal([]byte(fenced), &bad))

	// With extractJSON it parses cleanly.
	var good inference.ValidateWordFormResponse
	require.NoError(t, json.Unmarshal([]byte(extractJSON(fenced)), &good))
}

// TestExtractJSON_UnmarshalsGradeArray proves a fenced JSON ARRAY (the shape the
// batched reverse grader asks the model to return) parses into a
// []ValidateWordFormResponse after extractJSON — the batch path's parse step.
func TestExtractJSON_UnmarshalsGradeArray(t *testing.T) {
	fenced := "```json\n[" +
		"{ \"classification\": \"same_word\", \"reason\": \"exact match\", \"quality\": 5 }," +
		"{ \"classification\": \"synonym\", \"reason\": \"means the same as break the ice\", \"quality\": 4 }," +
		"{ \"classification\": \"wrong\", \"reason\": \"unrelated\", \"quality\": 1 }" +
		"]\n```"

	// Without extractJSON the fenced array fails to parse.
	var bad []inference.ValidateWordFormResponse
	require.Error(t, json.Unmarshal([]byte(fenced), &bad))

	// With extractJSON it parses into the slice, in order.
	var good []inference.ValidateWordFormResponse
	require.NoError(t, json.Unmarshal([]byte(extractJSON(fenced)), &good))
	require.Len(t, good, 3)
	assert.Equal(t, inference.ClassificationSameWord, good[0].Classification)
	assert.Equal(t, inference.ClassificationSynonym, good[1].Classification)
	assert.Equal(t, inference.ClassificationWrong, good[2].Classification)
	assert.Equal(t, 5, good[0].Quality)
}

func TestClient_getRequestBody(t *testing.T) {
	tests := []struct {
		name    string
		model   string
		args    inference.AnswerMeaningsRequest
		wantErr bool
	}{
		{
			name:  "single expression with context",
			model: "gpt-4",
			args: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "break the ice",
						Meaning:    "to initiate conversation in an awkward situation",
						Contexts: []inference.Context{
							{
								Context:             "She told a joke to break the ice at the party.",
								ReferenceDefinition: "to make people feel more relaxed",
								Usage:               "break the ice",
							},
						},
						IsExpressionInput: false,
					},
				},
			},
		},
		{
			name:  "multiple expressions",
			model: "gpt-4o-mini",
			args: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "piece of cake",
						Meaning:    "something easy",
						Contexts: []inference.Context{
							{Context: "The test was a piece of cake.", Usage: "piece of cake"},
						},
					},
					{
						Expression: "hit the road",
						Meaning:    "to leave",
						Contexts: []inference.Context{
							{Context: "We should hit the road before it gets dark.", Usage: "hit the road"},
						},
					},
				},
			},
		},
		{
			name:  "expression with is_expression_input true",
			model: "gpt-4",
			args: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression:        "runing",
						Meaning:           "to move quickly on foot",
						Contexts:          []inference.Context{{Context: "I was runing in the park."}},
						IsExpressionInput: true,
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &Client{model: tt.model}

			got, err := client.getRequestBody(tt.args)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			// Verify model
			assert.Equal(t, tt.model, got.Model)

			// Verify temperature
			assert.InDelta(t, 0.3, got.Temperature, 0.001)

			// Verify messages structure: system + few-shot examples (pairs) + user request
			assert.NotEmpty(t, got.Messages)
			assert.Equal(t, RoleSystem, got.Messages[0].Role)

			// Last message should be the user request
			lastMsg := got.Messages[len(got.Messages)-1]
			assert.Equal(t, RoleUser, lastMsg.Role)

			// Verify user request contains expressions
			for _, expr := range tt.args.Expressions {
				assert.Contains(t, lastMsg.Content, expr.Expression)
			}
		})
	}
}

func TestClient_AnswerMeanings(t *testing.T) {
	tests := []struct {
		name              string
		request           inference.AnswerMeaningsRequest
		mockServerHandler func(t *testing.T, w http.ResponseWriter, r *http.Request)
		maxRetryAttempts  *uint // nil means default (1)

		wantResponse    inference.AnswerMeaningsResponse
		wantError       bool
		wantErrorString string
	}{
		{
			name: "Success with single context and usage",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "run",
						Meaning:    "to move quickly",
						Contexts: []inference.Context{
							{
								Context: "I need to run to the store.",
								Usage:   "run",
							},
						},
						IsExpressionInput: false,
					},
				},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				// Verify request
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/chat/completions", r.URL.Path)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

				var reqBody ChatCompletionRequest
				err := json.NewDecoder(r.Body).Decode(&reqBody)
				require.NoError(t, err)
				assert.Equal(t, "gpt-4", reqBody.Model)
				assert.NotEmpty(t, reqBody.Messages)

				// Return mock response
				mockResponse := ChatCompletionResponse{
					ID:      "chatcmpl-123",
					Object:  "chat.completion",
					Created: 1677652288,
					Model:   "gpt-4",
					Choices: []Choice{
						{
							Index: 0,
							Message: ChoiceMessage{
								Role: RoleAssistant,
								Content: `[{
									"expression": "run",
									"is_expression_input": false,
									"meaning": "to move quickly",
									"answers": [
										{"correct": true, "context": "I need to run to the store."}
									]
								}]`,
							},
							FinishReason: "stop",
						},
					},
					Usage: Usage{
						PromptTokens:     100,
						CompletionTokens: 50,
						TotalTokens:      150,
					},
				}

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(mockResponse)
			},
			wantResponse: inference.AnswerMeaningsResponse{
				Answers: []inference.AnswerMeaning{
					{
						Expression: "run",
						Meaning:    "to move quickly",
						AnswersForContext: []inference.AnswersForContext{
							{Correct: true, Context: "I need to run to the store."},
						},
					},
				},
			},
			wantError: false,
		},
		{
			name: "Multiple contexts with different usage forms",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "run",
						Meaning:    "to move quickly",
						Contexts: []inference.Context{
							{
								Context: "I need to run to the store.",
								Usage:   "run",
							},
							{
								Context: "She runs a successful company.",
								Usage:   "runs",
							},
						},
						IsExpressionInput: false,
					},
				},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				// Verify request body contains usage field
				var reqBody ChatCompletionRequest
				err := json.NewDecoder(r.Body).Decode(&reqBody)
				require.NoError(t, err)

				var userMessage string
				for _, msg := range reqBody.Messages {
					if msg.Role == RoleUser {
						userMessage = msg.Content
						break
					}
				}
				assert.Contains(t, userMessage, "usage")

				mockResponse := ChatCompletionResponse{
					ID:      "chatcmpl-456",
					Object:  "chat.completion",
					Created: 1677652288,
					Model:   "gpt-4",
					Choices: []Choice{
						{
							Index: 0,
							Message: ChoiceMessage{
								Role: RoleAssistant,
								Content: `[{
									"expression": "run",
									"is_expression_input": false,
									"meaning": "to move quickly; to operate",
									"answers": [
										{"correct": true, "context": "I need to run to the store."},
										{"correct": false, "context": "She runs a successful company."}
									]
								}]`,
							},
							FinishReason: "stop",
						},
					},
				}

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(mockResponse)
			},

			wantResponse: inference.AnswerMeaningsResponse{
				Answers: []inference.AnswerMeaning{
					{
						Expression: "run",
						Meaning:    "to move quickly; to operate",
						AnswersForContext: []inference.AnswersForContext{
							{Correct: true, Context: "I need to run to the store."},
							{Correct: false, Context: "She runs a successful company."},
						},
					},
				},
			},
			wantError: false,
		},
		{
			name: "Empty expressions - no HTTP request",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				t.Error("HTTP request should not be made for empty expressions")
			},
			wantResponse: inference.AnswerMeaningsResponse{},
		},
		{
			name: "HTTP 500 error",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "test",
						Meaning:    "a test",
						Contexts: []inference.Context{
							{Context: "This is a test.", Usage: "test"},
						},
					},
				},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`{"error": {"message": "Internal server error"}}`))
			},
			wantError: true,
		},
		{
			name: "Invalid JSON response",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "test",
						Meaning:    "a test",
						Contexts: []inference.Context{
							{Context: "This is a test.", Usage: "test"},
						},
					},
				},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					ID:      "chatcmpl-789",
					Object:  "chat.completion",
					Created: 1677652288,
					Model:   "gpt-4",
					Choices: []Choice{
						{
							Index: 0,
							Message: ChoiceMessage{
								Role:    RoleAssistant,
								Content: `invalid json content`,
							},
							FinishReason: "stop",
						},
					},
				}

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(mockResponse)
			},

			wantError:       true,
			wantErrorString: "json.Unmarshal",
		},
		{
			name: "non-retryable HTTP 400 error",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "test",
						Meaning:    "a trial",
						Contexts:   []inference.Context{{Context: "This is a test.", Usage: "test"}},
					},
				},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"error": {"message": "bad request"}}`))
			},
			maxRetryAttempts: uintPtr(2),
			wantError:        true,
			wantErrorString:  "provider error 400",
		},
		{
			name: "empty choices in response",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "test",
						Meaning:    "a trial",
						Contexts:   []inference.Context{{Context: "This is a test.", Usage: "test"}},
					},
				},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					Choices: []Choice{},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			maxRetryAttempts: uintPtr(0),
			wantError:        true,
			wantErrorString:  "empty response body or choices",
		},
		{
			name: "empty content in response",
			request: inference.AnswerMeaningsRequest{
				Expressions: []inference.Expression{
					{
						Expression: "test",
						Meaning:    "a trial",
						Contexts:   []inference.Context{{Context: "This is a test.", Usage: "test"}},
					},
				},
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					Choices: []Choice{
						{
							Message: ChoiceMessage{
								Role:    RoleAssistant,
								Content: "",
							},
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			maxRetryAttempts: uintPtr(0),
			wantError:        true,
			wantErrorString:  "empty response content",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create mock HTTP server
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tt.mockServerHandler(t, w, r)
			}))
			defer server.Close()

			retryAttempts := uint(1)
			if tt.maxRetryAttempts != nil {
				retryAttempts = *tt.maxRetryAttempts
			}

			// Create client with mock server
			client := &Client{
				httpClient:       resty.New().SetBaseURL(server.URL),
				model:            "gpt-4",
				maxRetryAttempts: retryAttempts,
			}

			// Execute test
			ctx := context.Background()
			gotResponse, gotErr := client.AnswerMeanings(ctx, tt.request)

			// Assert error expectations
			if tt.wantError {
				require.Error(t, gotErr)
				if tt.wantErrorString != "" {
					assert.Contains(t, gotErr.Error(), tt.wantErrorString)
				}
				return
			}

			require.NoError(t, gotErr)
			require.Equal(t, tt.wantResponse, gotResponse)
		})
	}
}

func TestClient_ValidateWordForm(t *testing.T) {
	tests := []struct {
		name              string
		request           inference.ValidateWordFormRequest
		mockServerHandler func(t *testing.T, w http.ResponseWriter, r *http.Request)
		maxRetryAttempts  *uint // nil means default (0)
		wantResponse      inference.ValidateWordFormResponse
		wantError         bool
		wantErrorString   string
	}{
		{
			name: "same_word classification",
			request: inference.ValidateWordFormRequest{
				Expected:   "run",
				UserAnswer: "ran",
				Meaning:    "to move quickly on foot",
				Context:    "I need to run to the store.",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/chat/completions", r.URL.Path)

				mockResponse := ChatCompletionResponse{
					Choices: []Choice{
						{
							Message: ChoiceMessage{
								Role:    RoleAssistant,
								Content: `{"classification": "same_word", "reason": "ran is the past tense of run"}`,
							},
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			wantResponse: inference.ValidateWordFormResponse{
				Classification: inference.ClassificationSameWord,
				Reason:         "ran is the past tense of run",
			},
		},
		{
			name: "synonym classification",
			request: inference.ValidateWordFormRequest{
				Expected:   "happy",
				UserAnswer: "joyful",
				Meaning:    "feeling pleasure",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					Choices: []Choice{
						{
							Message: ChoiceMessage{
								Role:    RoleAssistant,
								Content: `{"classification": "synonym", "reason": "joyful is a synonym of happy"}`,
							},
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			wantResponse: inference.ValidateWordFormResponse{
				Classification: inference.ClassificationSynonym,
				Reason:         "joyful is a synonym of happy",
			},
		},
		{
			name: "wrong classification",
			request: inference.ValidateWordFormRequest{
				Expected:   "happy",
				UserAnswer: "sad",
				Meaning:    "feeling pleasure",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					Choices: []Choice{
						{
							Message: ChoiceMessage{
								Role:    RoleAssistant,
								Content: `{"classification": "wrong", "reason": "sad is an antonym of happy"}`,
							},
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			wantResponse: inference.ValidateWordFormResponse{
				Classification: inference.ClassificationWrong,
				Reason:         "sad is an antonym of happy",
			},
		},
		{
			name: "HTTP error",
			request: inference.ValidateWordFormRequest{
				Expected:   "test",
				UserAnswer: "test",
				Meaning:    "a trial",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`{"error": "server error"}`))
			},
			wantError: true,
		},
		{
			name: "empty choices in response",
			request: inference.ValidateWordFormRequest{
				Expected:   "test",
				UserAnswer: "test",
				Meaning:    "a trial",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					Choices: []Choice{},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			wantError:       true,
			wantErrorString: "empty response body or choices",
		},
		{
			name: "empty content in response",
			request: inference.ValidateWordFormRequest{
				Expected:   "test",
				UserAnswer: "test",
				Meaning:    "a trial",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					Choices: []Choice{
						{
							Message: ChoiceMessage{
								Role:    RoleAssistant,
								Content: "",
							},
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			wantError:       true,
			wantErrorString: "empty response content",
		},
		{
			name: "invalid JSON in response content",
			request: inference.ValidateWordFormRequest{
				Expected:   "test",
				UserAnswer: "test",
				Meaning:    "a trial",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				mockResponse := ChatCompletionResponse{
					Choices: []Choice{
						{
							Message: ChoiceMessage{
								Role:    RoleAssistant,
								Content: "not valid json",
							},
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mockResponse)
			},
			wantError:       true,
			wantErrorString: "json.Unmarshal",
		},
		{
			name: "non-retryable HTTP 400 error",
			request: inference.ValidateWordFormRequest{
				Expected:   "test",
				UserAnswer: "test",
				Meaning:    "a trial",
			},
			mockServerHandler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"error": "bad request"}`))
			},
			maxRetryAttempts: uintPtr(2),
			wantError:        true,
			wantErrorString:  "provider error 400",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tt.mockServerHandler(t, w, r)
			}))
			defer server.Close()

			var retryAttempts uint
			if tt.maxRetryAttempts != nil {
				retryAttempts = *tt.maxRetryAttempts
			}

			client := &Client{
				httpClient:       resty.New().SetBaseURL(server.URL),
				model:            "gpt-4",
				maxRetryAttempts: retryAttempts,
			}

			ctx := context.Background()
			got, err := client.ValidateWordForm(ctx, tt.request)

			if tt.wantError {
				require.Error(t, err)
				if tt.wantErrorString != "" {
					assert.Contains(t, err.Error(), tt.wantErrorString)
				}
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantResponse, got)
		})
	}
}

// TestClient_ValidateWordFormBatch proves the batched reverse grader makes ONE
// HTTP request for N items, parses a (fenced) JSON array back into
// []ValidateWordFormResponse in order, and reports a length mismatch as
// inference.ErrMalformedResponse (the signal the service uses to fall back).
func TestClient_ValidateWordFormBatch(t *testing.T) {
	params := []inference.ValidateWordFormRequest{
		{Expected: "run", UserAnswer: "ran", Meaning: "to move quickly on foot"},
		{Expected: "happy", UserAnswer: "joyful", Meaning: "feeling pleasure"},
		{Expected: "hot", UserAnswer: "cold", Meaning: "having a high temperature"},
	}

	t.Run("one request returns an ordered array", func(t *testing.T) {
		var callCount int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/chat/completions", r.URL.Path)
			// Wrap in a markdown fence to prove extractJSON handles the array.
			// Each object echoes its "index" (the caller maps back by Index).
			content := "```json\n[" +
				`{"index":0,"classification":"same_word","reason":"ran is a form of run","quality":5},` +
				`{"index":1,"classification":"synonym","reason":"joyful ~ happy","quality":4},` +
				`{"index":2,"classification":"wrong","reason":"cold is the opposite","quality":1}` +
				"]\n```"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ChatCompletionResponse{
				Choices: []Choice{{Message: ChoiceMessage{Role: RoleAssistant, Content: content}}},
			})
		}))
		defer server.Close()

		client := &Client{httpClient: resty.New().SetBaseURL(server.URL), model: "gpt-4"}
		got, err := client.ValidateWordFormBatch(context.Background(), params)
		require.NoError(t, err)
		assert.Equal(t, 1, callCount, "the whole batch must be graded in ONE request")
		require.Len(t, got, 3)
		assert.Equal(t, inference.ClassificationSameWord, got[0].Classification)
		assert.Equal(t, inference.ClassificationSynonym, got[1].Classification)
		assert.Equal(t, inference.ClassificationWrong, got[2].Classification)
		assert.Equal(t, 5, got[0].Quality)
		// The echoed indices are parsed so the caller can map by identity.
		assert.Equal(t, 0, got[0].Index)
		assert.Equal(t, 1, got[1].Index)
		assert.Equal(t, 2, got[2].Index)
	})

	t.Run("wrong-length array is a malformed response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Only two objects for three items.
			content := `[{"classification":"same_word","reason":"a","quality":5},{"classification":"wrong","reason":"b","quality":1}]`
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ChatCompletionResponse{
				Choices: []Choice{{Message: ChoiceMessage{Role: RoleAssistant, Content: content}}},
			})
		}))
		defer server.Close()

		client := &Client{httpClient: resty.New().SetBaseURL(server.URL), model: "gpt-4"}
		_, err := client.ValidateWordFormBatch(context.Background(), params)
		require.Error(t, err)
		assert.ErrorIs(t, err, inference.ErrMalformedResponse)
	})

	t.Run("empty input makes no request", func(t *testing.T) {
		got, err := (&Client{model: "gpt-4"}).ValidateWordFormBatch(context.Background(), nil)
		require.NoError(t, err)
		assert.Nil(t, got)
	})
}

func TestNewClient(t *testing.T) {
	client := NewClient("test-key", "gpt-4", 3)
	assert.NotNil(t, client)
	assert.Equal(t, "gpt-4", client.GetModel())
	assert.Equal(t, uint(3), client.maxRetryAttempts)
}

func TestClient_GetModel(t *testing.T) {
	client := &Client{model: "gpt-4o-mini"}
	assert.Equal(t, "gpt-4o-mini", client.GetModel())
}

func TestNewClient_BaseURL(t *testing.T) {
	tests := []struct {
		name string
		opts []Option
		want string
	}{
		{
			name: "defaults to the OpenAI endpoint",
			opts: nil,
			want: DefaultBaseURL,
		},
		{
			name: "WithBaseURL overrides the endpoint",
			opts: []Option{WithBaseURL("https://generativelanguage.googleapis.com/v1beta/openai")},
			want: "https://generativelanguage.googleapis.com/v1beta/openai",
		},
		{
			name: "empty WithBaseURL keeps the default",
			opts: []Option{WithBaseURL("")},
			want: DefaultBaseURL,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient("test-key", "gpt-4", 0, tt.opts...)
			defer func() { _ = client.Close() }()
			assert.Equal(t, tt.want, client.BaseURL())
		})
	}
}

func TestClient_Close(t *testing.T) {
	client := NewClient("test-key", "gpt-4", 3)
	err := client.Close()
	assert.NoError(t, err)
}

// TestGetRequestBody_GradesAgainstStoredMeaning pins the grader-prompt contract
// that fixes the two standard-quiz grading failures:
//
//	(A) the grader substituting its own dictionary definition for the word, and
//	(B) the grader rejecting correct paraphrases of the stored meaning.
//
// It verifies the prompt names the notebook's stored meaning (reference_meaning)
// as the sole authoritative ground truth, tells the model to accept paraphrases,
// and does NOT invite it to supply its own definition or grade from outside
// knowledge. It also confirms reference_meaning is serialized into the request.
func TestGetRequestBody_GradesAgainstStoredMeaning(t *testing.T) {
	client := &Client{model: "gpt-4"}
	got, err := client.getRequestBody(inference.AnswerMeaningsRequest{
		Expressions: []inference.Expression{
			{
				Expression:       "bank",
				Meaning:          "the ground next to a river", // the learner's answer
				ReferenceMeaning: "the land alongside a river", // the notebook's stored meaning
			},
		},
	})
	require.NoError(t, err)

	system := strings.ToLower(got.Messages[0].Content)

	// Positive: the stored meaning is the sole authoritative ground truth, and
	// paraphrases/synonyms must be accepted (fixes B).
	assert.Contains(t, system, "reference_meaning")
	assert.Contains(t, system, "authoritative")
	assert.Contains(t, system, "paraphrase")

	// Negative (fixes A): the model must NOT introduce its own definition or grade
	// from outside knowledge, and the old instruction that told it to author the
	// "canonical meaning that best fits" is gone.
	assert.Contains(t, system, "must not introduce")
	assert.Contains(t, system, "your own knowledge")
	assert.NotContains(t, system, "canonical meaning that best fits",
		"the prompt must not ask the model to author its own definition")

	// The stored meaning is actually serialized into the request sent to the model.
	last := got.Messages[len(got.Messages)-1].Content
	assert.Contains(t, last, "reference_meaning")
	assert.Contains(t, last, "the land alongside a river")
}

// TestValidateWordFormRules pins the shared reverse-quiz rules: the stored
// meaning and accepted forms are ground truth, spelling is strict for a single
// word and lenient for a multi-word expression, and the reason is one short
// sentence to the learner.
func TestValidateWordFormRules(t *testing.T) {
	for _, want := range []string{
		"GROUND TRUTH",
		"AUTHORITATIVE",
		`every entry of "accepted_forms" are correct answers`,
		`NEVER "synonym": "lost his way" for "lose one's way", "broke my promise" for "break one's promise"`,
		`Single word: a misspelling is "wrong"`,
		`Spelling variants such as "colour"/"color" stay "same_word"`,
		"Multi-word expression (idiom, phrasal verb, fixed phrase): ignore spelling mistakes",
		`One short sentence written to the learner as "you"`,
		"Do not start with or restate the verdict",
		"Never define the expected word",
	} {
		assert.Contains(t, validateWordFormRules, want)
	}
	assert.NotContains(t, validateWordFormRules, "small spelling errors that clearly show the user knows the word")
}

// TestValidateWordForm_PromptsShareRulesAndSendAcceptedForms checks that both
// the single-answer and the batched prompt embed validateWordFormRules and
// pass the card's accepted forms to the model.
func TestValidateWordForm_PromptsShareRulesAndSendAcceptedForms(t *testing.T) {
	params := inference.ValidateWordFormRequest{
		Expected:      "step on someone's toes",
		AcceptedForms: []string{"step on someone's toes", "stepped on my toes"},
		UserAnswer:    "stepped over my toes",
		Meaning:       "to upset someone",
	}
	capture := func(t *testing.T, content string) (*ChatCompletionRequest, *Client) {
		got := &ChatCompletionRequest{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.NoError(t, json.NewDecoder(r.Body).Decode(got))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ChatCompletionResponse{
				Choices: []Choice{{Message: ChoiceMessage{Role: RoleAssistant, Content: content}}},
			})
		}))
		t.Cleanup(server.Close)
		return got, &Client{httpClient: resty.New().SetBaseURL(server.URL), model: "gpt-4"}
	}

	t.Run("single answer", func(t *testing.T) {
		got, client := capture(t, `{"classification":"wrong","reason":"You changed the preposition.","quality":1}`)
		_, err := client.ValidateWordForm(context.Background(), params)
		require.NoError(t, err)
		require.Len(t, got.Messages, 2)
		assert.Contains(t, got.Messages[0].Content, validateWordFormRules)
		assert.Contains(t, got.Messages[1].Content, "Also accepted (forms used on this card): step on someone's toes; stepped on my toes")
	})

	t.Run("batch", func(t *testing.T) {
		got, client := capture(t, `[{"index":0,"classification":"wrong","reason":"You changed the preposition.","quality":1}]`)
		_, err := client.ValidateWordFormBatch(context.Background(), []inference.ValidateWordFormRequest{params})
		require.NoError(t, err)
		require.Len(t, got.Messages, 2)
		assert.Contains(t, got.Messages[0].Content, validateWordFormRules)
		var items []validateWordFormBatchItem
		require.NoError(t, json.Unmarshal([]byte(got.Messages[1].Content), &items))
		require.Len(t, items, 1)
		assert.Equal(t, params.AcceptedForms, items[0].AcceptedForms)
	})
}

// sentenceServer is a fake Chat Completions endpoint that answers every request
// with content, records each request body, and counts calls.
func sentenceServer(t *testing.T, status int, content string) (*httptest.Server, *[]ChatCompletionRequest) {
	t.Helper()
	var requests []ChatCompletionRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ChatCompletionRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		requests = append(requests, req)
		w.Header().Set("Content-Type", "application/json")
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(content))
			return
		}
		_ = json.NewEncoder(w).Encode(ChatCompletionResponse{
			Choices: []Choice{{Message: ChoiceMessage{Role: RoleAssistant, Content: content}}},
		})
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func TestClient_GradeSentences(t *testing.T) {
	params := []inference.GradeSentenceRequest{
		{Word: "break the ice", Meaning: "to make people feel relaxed", Sentence: "she told a joke to break the ice at the meeting", ResponseTimeMs: 9000},
		{Word: "lose one's temper", Meaning: "to become angry", Sentence: "I learned the word lose one's temper today."},
	}

	t.Run("one request; results mapped back by index", func(t *testing.T) {
		// Out of order and fenced, as Gemini returns it.
		content := "```json\n[" +
			`{"index":1,"correct":false,"reason":"You talk about the expression instead of using it.","corrected_sentence":"I learned the word lose one's temper today.","grammar_note":"","quality":1},` +
			`{"index":0,"correct":true,"reason":"You use it for easing tension at a meeting.","corrected_sentence":"She told a joke to break the ice at the meeting.","grammar_note":"Start a sentence with a capital letter and end it with a period.","quality":4}` +
			"]\n```"
		server, requests := sentenceServer(t, http.StatusOK, content)
		client := &Client{httpClient: resty.New().SetBaseURL(server.URL), model: "gpt-4"}

		got, err := client.GradeSentences(context.Background(), params)
		require.NoError(t, err)
		require.Len(t, *requests, 1, "the whole batch is graded in ONE request")
		require.Len(t, got, 2)
		assert.True(t, got[0].Correct)
		assert.Equal(t, "She told a joke to break the ice at the meeting.", got[0].CorrectedSentence)
		assert.Equal(t, "Start a sentence with a capital letter and end it with a period.", got[0].GrammarNote)
		assert.Equal(t, 4, got[0].Quality)
		assert.False(t, got[1].Correct)
		assert.Equal(t, 1, got[1].Quality)

		// The prompt: the usage rules in the system message, every item with its
		// index, word, meaning and sentence in the user message.
		req := (*requests)[0]
		require.Len(t, req.Messages, 2)
		assert.Equal(t, RoleSystem, req.Messages[0].Role)
		for _, rule := range []string{"You decide.", "talks ABOUT the expression as words", "explains what it means", "DIFFERENT sense", "filled placeholders", "GRAMMAR CORRECTIONS", "never affect \"correct\"", "corrected_sentence", "grammar_note", "WORKED EXAMPLES"} {
			assert.Contains(t, req.Messages[0].Content, rule)
		}
		// A small slip in the expression's own form (article, particle,
		// agreement) is a grammar correction, not a usage error.
		// The model reasons before deciding, treats wording slips and filled
		// placeholders as correct, and never writes a placeholder back.
		prompt := req.Messages[0].Content
		assert.Less(t, strings.Index(prompt, `"analysis"`), strings.Index(prompt, `"correct": true | false`))
		assert.Contains(t, prompt, "wording slips inside the expression")
		assert.Contains(t, prompt, "NEVER write \"one's\", \"someone\", \"something\" or \"oneself\" back")
		assert.Contains(t, prompt, "is NEVER this, however short or simple it is")
		assert.NotContains(t, prompt, "wrong grammar pattern that breaks its meaning")
		var items []gradeSentenceItem
		require.NoError(t, json.Unmarshal([]byte(req.Messages[1].Content), &items))
		assert.Equal(t, []gradeSentenceItem{
			{Index: 0, Word: "break the ice", Meaning: "to make people feel relaxed", Sentence: "she told a joke to break the ice at the meeting", ResponseTimeMs: 9000},
			{Index: 1, Word: "lose one's temper", Meaning: "to become angry", Sentence: "I learned the word lose one's temper today."},
		}, items)
	})

	malformed := map[string]string{
		"wrong length":    `[{"index":0,"correct":true,"reason":"a","corrected_sentence":"a","grammar_note":"","quality":4}]`,
		"repeated index":  `[{"index":0,"correct":true},{"index":0,"correct":false}]`,
		"index too large": `[{"index":0,"correct":true},{"index":2,"correct":false}]`,
		"not JSON":        `I think both sentences are fine.`,
	}
	for name, content := range malformed {
		t.Run(name+" is a malformed response", func(t *testing.T) {
			server, _ := sentenceServer(t, http.StatusOK, content)
			client := &Client{httpClient: resty.New().SetBaseURL(server.URL), model: "gpt-4"}
			_, err := client.GradeSentences(context.Background(), params)
			require.Error(t, err)
			assert.ErrorIs(t, err, inference.ErrMalformedResponse)
		})
	}

	t.Run("quota failure is typed and not retried", func(t *testing.T) {
		server, requests := sentenceServer(t, http.StatusTooManyRequests,
			`{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`)
		client := &Client{httpClient: resty.New().SetBaseURL(server.URL), model: "gpt-4", maxRetryAttempts: 3}
		_, err := client.GradeSentences(context.Background(), params)
		var pe *inference.ProviderError
		require.True(t, errors.As(err, &pe))
		assert.True(t, pe.IsQuota())
		assert.Len(t, *requests, 1)
	})

	t.Run("empty input makes no request", func(t *testing.T) {
		got, err := (&Client{model: "gpt-4"}).GradeSentences(context.Background(), nil)
		require.NoError(t, err)
		assert.Nil(t, got)
	})
}

// Newer models accept only their default temperature and answer any other
// value with a 400 naming the parameter. The client resends that request
// without it, leaves it out from then on, and never retries other 400s.
func TestClient_RetriesWithoutTemperatureWhenTheModelRejectsIt(t *testing.T) {
	type seen struct{ temperature bool }
	var requests []seen
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		_, hasTemperature := body["temperature"]
		requests = append(requests, seen{temperature: hasTemperature})
		w.Header().Set("Content-Type", "application/json")
		if hasTemperature {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported value: 'temperature' does not support 0.1 with this model. Only the default (1) value is supported.","type":"invalid_request_error","param":"temperature","code":"unsupported_value"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"[{\"index\":0,\"analysis\":\"uses it\",\"correct\":true,\"reason\":\"ok\",\"corrected_sentence\":\"She broke the ice.\",\"grammar_note\":\"\",\"quality\":4}]"}}]}`))
	}))
	defer server.Close()
	client := NewClient("test-key", "new-model", 1, WithBaseURL(server.URL))
	params := []inference.GradeSentenceRequest{{Word: "break the ice", Meaning: "to make people feel relaxed", Sentence: "She broke the ice."}}

	got, err := client.GradeSentences(context.Background(), params)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.True(t, got[0].Correct)
	assert.Equal(t, []seen{{temperature: true}, {temperature: false}}, requests, "rejected once, then resent without temperature")

	requests = nil
	_, err = client.GradeSentences(context.Background(), params)
	require.NoError(t, err)
	assert.Equal(t, []seen{{temperature: false}}, requests, "later requests leave temperature out")
}

func TestClient_DoesNotRetryOtherBadRequests(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"The model 'no-such-model' does not exist","type":"invalid_request_error","code":"model_not_found"}}`))
	}))
	defer server.Close()
	client := NewClient("test-key", "no-such-model", 1, WithBaseURL(server.URL))

	_, err := client.GradeSentences(context.Background(), []inference.GradeSentenceRequest{{Word: "w", Meaning: "m", Sentence: "s"}})
	var pe *inference.ProviderError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, http.StatusBadRequest, pe.StatusCode)
	assert.Equal(t, "model_not_found", pe.Code)
	assert.Equal(t, 1, calls, "a 400 that isn't about temperature is not resent")
}

// The meaning grader accepts the verdict where models actually put it, and a
// reply with no verdict for an expression is a malformed response — never a
// silent "incorrect".
func TestClient_AnswerMeanings_VerdictShapes(t *testing.T) {
	reply := func(content string) *httptest.Server {
		body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}}})
		require.NoError(t, err)
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		}))
	}
	req := inference.AnswerMeaningsRequest{Expressions: []inference.Expression{{Expression: "cool as a cucumber", Meaning: "very calm", ReferenceMeaning: "calm and relaxed"}}}

	for name, content := range map[string]string{
		"answers array (the prompt's shape)": `[{"expression":"cool as a cucumber","meaning":"calm and relaxed","answers":[{"correct":true,"reason":"same meaning","quality":4}]}]`,
		"verdict on the expression":          `[{"expression":"cool as a cucumber","meaning":"calm and relaxed","correct":true,"reason":"same meaning","quality":4}]`,
		"answers as one object":              `[{"expression":"cool as a cucumber","meaning":"calm and relaxed","answers":{"correct":true,"reason":"same meaning","quality":4}}]`,
	} {
		t.Run(name, func(t *testing.T) {
			server := reply(content)
			defer server.Close()
			client := NewClient("test-key", "test-model", 0, WithBaseURL(server.URL))
			got, err := client.AnswerMeanings(context.Background(), req)
			require.NoError(t, err)
			require.Len(t, got.Answers, 1)
			require.Len(t, got.Answers[0].AnswersForContext, 1)
			assert.True(t, got.Answers[0].AnswersForContext[0].Correct)
			assert.Equal(t, "same meaning", got.Answers[0].AnswersForContext[0].Reason)
			assert.Equal(t, 4, got.Answers[0].AnswersForContext[0].Quality)
		})
	}

	for name, content := range map[string]string{
		"no verdict at all":         `[{"expression":"cool as a cucumber","meaning":"calm and relaxed"}]`,
		"empty answers":             `[{"expression":"cool as a cucumber","meaning":"calm and relaxed","answers":[]}]`,
		"an answer without correct": `[{"expression":"cool as a cucumber","meaning":"calm and relaxed","answers":[{"reason":"?"}]}]`,
	} {
		t.Run(name+" is malformed", func(t *testing.T) {
			server := reply(content)
			defer server.Close()
			client := NewClient("test-key", "test-model", 0, WithBaseURL(server.URL))
			_, err := client.AnswerMeanings(context.Background(), req)
			require.ErrorIs(t, err, inference.ErrMalformedResponse)
		})
	}
}

// A root meaning or a card without example sentences sends no contexts; the
// prompt must still ask for exactly one verdict (some models otherwise return
// "answers": []) and show a worked example of it.
func TestClient_AnswerMeanings_PromptCoversNoContexts(t *testing.T) {
	var got ChatCompletionRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"[{\"expression\":\"x (Latin root)\",\"meaning\":\"to pour\",\"answers\":[{\"correct\":true,\"context\":\"\",\"reason\":\"same\",\"quality\":4}]}]"}}]}`))
	}))
	defer server.Close()
	client := NewClient("test-key", "test-model", 0, WithBaseURL(server.URL))

	_, err := client.AnswerMeanings(context.Background(), inference.AnswerMeaningsRequest{Expressions: []inference.Expression{
		{Expression: "x (Latin root)", Meaning: "to pour", ReferenceMeaning: "to pour"},
	}})
	require.NoError(t, err)

	require.NotEmpty(t, got.Messages)
	assert.Contains(t, got.Messages[0].Content, `"answers" is NEVER an empty array`)
	var exampleWithoutContexts bool
	for i, m := range got.Messages[1 : len(got.Messages)-1] {
		if m.Role == RoleUser && !strings.Contains(m.Content, `"contexts"`) {
			exampleWithoutContexts = true
			assert.Contains(t, got.Messages[i+2].Content, `"context":""`, "the example answers with one verdict and an empty context")
		}
	}
	assert.True(t, exampleWithoutContexts, "a worked example grades an expression with no contexts")
}
