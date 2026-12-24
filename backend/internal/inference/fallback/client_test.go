package fallback

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/inference"
)

// fakeClient is a spy inference.Client: it returns a preset error from every
// method and records how many times each was called, tagging its results with
// `name` so a test can tell which provider answered.
type fakeClient struct {
	name          string
	err           error
	answerCalls   int
	validateCalls int
	batchCalls    int
	lookupCalls   int
	gradeCalls    int
	sentenceCalls int
}

func (f *fakeClient) AnswerMeanings(context.Context, inference.AnswerMeaningsRequest) (inference.AnswerMeaningsResponse, error) {
	f.answerCalls++
	return inference.AnswerMeaningsResponse{Answers: []inference.AnswerMeaning{{Expression: f.name}}}, f.err
}
func (f *fakeClient) ValidateWordForm(context.Context, inference.ValidateWordFormRequest) (inference.ValidateWordFormResponse, error) {
	f.validateCalls++
	return inference.ValidateWordFormResponse{Reason: f.name}, f.err
}
func (f *fakeClient) ValidateWordFormBatch(_ context.Context, params []inference.ValidateWordFormRequest) ([]inference.ValidateWordFormResponse, error) {
	f.batchCalls++
	out := make([]inference.ValidateWordFormResponse, len(params))
	for i := range params {
		out[i] = inference.ValidateWordFormResponse{Index: i, Reason: f.name}
	}
	return out, f.err
}
func (f *fakeClient) LookupWord(context.Context, inference.LookupWordRequest) (inference.LookupWordResponse, error) {
	f.lookupCalls++
	return inference.LookupWordResponse{}, f.err
}
func (f *fakeClient) GradeCorrection(context.Context, inference.GradeCorrectionRequest) (inference.GradeCorrectionResponse, error) {
	f.gradeCalls++
	return inference.GradeCorrectionResponse{Reason: f.name}, f.err
}

func (f *fakeClient) GradeSentences(_ context.Context, params []inference.GradeSentenceRequest) ([]inference.GradeSentenceResponse, error) {
	f.sentenceCalls++
	out := make([]inference.GradeSentenceResponse, len(params))
	for i := range params {
		out[i] = inference.GradeSentenceResponse{Index: i, Reason: f.name}
	}
	return out, f.err
}

// TestFallback_GradeSentences_RetriesWholeBatch pins that a rate-limited
// sentence batch is re-sent ONCE, whole, to the secondary, and that any other
// error is returned from the primary.
func TestFallback_GradeSentences_RetriesWholeBatch(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		wantErr       bool
		wantSecondary int
	}{
		{"rate limit fails over", &inference.ProviderError{Provider: "openai", StatusCode: 429}, false, 1},
		{"malformed batch stays on primary", fmt.Errorf("bad: %w", inference.ErrMalformedResponse), true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			primary := &fakeClient{name: "primary", err: tt.err}
			secondary := &fakeClient{name: "secondary"}
			params := []inference.GradeSentenceRequest{{Word: "break the ice"}, {Word: "lose one's temper"}}
			got, err := NewClient(primary, secondary).GradeSentences(context.Background(), params)
			assert.Equal(t, 1, primary.sentenceCalls)
			assert.Equal(t, tt.wantSecondary, secondary.sentenceCalls)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, "secondary", got[0].Reason)
		})
	}
}

func TestFallback_PrimarySucceeds_SecondaryUntouched(t *testing.T) {
	primary := &fakeClient{name: "primary", err: nil}
	secondary := &fakeClient{name: "secondary"}
	c := NewClient(primary, secondary)

	res, err := c.AnswerMeanings(context.Background(), inference.AnswerMeaningsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "primary", res.Answers[0].Expression)
	assert.Equal(t, 1, primary.answerCalls)
	assert.Equal(t, 0, secondary.answerCalls, "secondary must not be called when primary succeeds")
}

func TestFallback_RateLimit_FailsOverToSecondary(t *testing.T) {
	rateLimit := fmt.Errorf("grade answer: %w", errors.New("response error 429: Too Many Requests"))
	primary := &fakeClient{name: "primary", err: rateLimit}
	secondary := &fakeClient{name: "secondary", err: nil}
	c := NewClient(primary, secondary)

	res, err := c.GradeCorrection(context.Background(), inference.GradeCorrectionRequest{})
	require.NoError(t, err, "the secondary answered, so the call succeeds")
	assert.Equal(t, "secondary", res.Reason)
	assert.Equal(t, 1, primary.gradeCalls)
	assert.Equal(t, 1, secondary.gradeCalls)
}

func TestFallback_QuotaSignals_FailOver(t *testing.T) {
	for _, sig := range []string{
		"insufficient_quota",
		"RESOURCE_EXHAUSTED: quota exceeded",
		"429 rate limit reached",
		"too many requests",
	} {
		primary := &fakeClient{name: "primary", err: errors.New(sig)}
		secondary := &fakeClient{name: "secondary"}
		c := NewClient(primary, secondary)
		_, err := c.ValidateWordForm(context.Background(), inference.ValidateWordFormRequest{})
		require.NoError(t, err, "signal %q should fail over", sig)
		assert.Equal(t, 1, secondary.validateCalls, "signal %q should reach the secondary", sig)
	}
}

// TestFallback_TypedProviderError_Classifies pins failover on the TYPED
// *inference.ProviderError (status/code), independent of the error body wording:
// a 429 rate-limit or a quota exhaustion fails over; a 5xx or invalid-key does
// not. This is the reliable path for Gemini/OpenAI 429s surfaced as ProviderError.
func TestFallback_TypedProviderError_Classifies(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantOver bool
	}{
		{"gemini 429 resource_exhausted", &inference.ProviderError{Provider: "gemini", StatusCode: 429, Code: "RESOURCE_EXHAUSTED"}, true},
		{"openai 429 insufficient_quota", &inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota"}, true},
		{"quota 402", &inference.ProviderError{Provider: "openai", StatusCode: 402}, true},
		{"wrapped 429", fmt.Errorf("grade correction: %w", &inference.ProviderError{Provider: "gemini", StatusCode: 429}), true},
		{"server 500 (no failover)", &inference.ProviderError{Provider: "openai", StatusCode: 500}, false},
		{"invalid key 401 (no failover)", &inference.ProviderError{Provider: "openai", StatusCode: 401, Code: "invalid_api_key"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			primary := &fakeClient{name: "primary", err: tc.err}
			secondary := &fakeClient{name: "secondary"}
			c := NewClient(primary, secondary)
			res, err := c.GradeCorrection(context.Background(), inference.GradeCorrectionRequest{})
			assert.Equal(t, 1, primary.gradeCalls, "primary is always called exactly once")
			if tc.wantOver {
				require.NoError(t, err)
				assert.Equal(t, "secondary", res.Reason)
				assert.Equal(t, 1, secondary.gradeCalls, "rate-limit/quota must fail over to the secondary once")
			} else {
				require.Error(t, err)
				assert.Equal(t, 0, secondary.gradeCalls, "non-rate-limit/quota typed error must not fail over")
			}
		})
	}
}

func TestFallback_NonRateLimitError_NoFailover(t *testing.T) {
	boom := errors.New("failed to grade answer: connection reset by peer")
	primary := &fakeClient{name: "primary", err: boom}
	secondary := &fakeClient{name: "secondary"}
	c := NewClient(primary, secondary)

	_, err := c.AnswerMeanings(context.Background(), inference.AnswerMeaningsRequest{})
	require.ErrorIs(t, err, boom, "a non-rate-limit error is returned from the primary as-is")
	assert.Equal(t, 0, secondary.answerCalls, "no fallback on a non-rate-limit error")
}

func TestFallback_MalformedBatch_NoFailover(t *testing.T) {
	// A malformed batch is NOT a quota problem: it must NOT fail over (the caller
	// has its own per-item fallback). It stays a single primary batch call.
	primary := &fakeClient{name: "primary", err: fmt.Errorf("batch parse: %w", inference.ErrMalformedResponse)}
	secondary := &fakeClient{name: "secondary"}
	c := NewClient(primary, secondary)

	_, err := c.ValidateWordFormBatch(context.Background(), []inference.ValidateWordFormRequest{{}, {}})
	require.ErrorIs(t, err, inference.ErrMalformedResponse)
	assert.Equal(t, 1, primary.batchCalls)
	assert.Equal(t, 0, secondary.batchCalls, "malformed batch must not fan out to the secondary")
}

func TestFallback_RateLimitedBatch_RetriesWholeBatchOnce(t *testing.T) {
	// A rate-limited batch retries as ONE batch call on the secondary — never N
	// per-item calls (which would re-burst the quota).
	primary := &fakeClient{name: "primary", err: errors.New("response error 429")}
	secondary := &fakeClient{name: "secondary", err: nil}
	c := NewClient(primary, secondary)

	res, err := c.ValidateWordFormBatch(context.Background(), []inference.ValidateWordFormRequest{{}, {}, {}})
	require.NoError(t, err)
	require.Len(t, res, 3)
	assert.Equal(t, "secondary", res[0].Reason)
	assert.Equal(t, 1, primary.batchCalls)
	assert.Equal(t, 1, secondary.batchCalls, "exactly one secondary batch call, not per-item")
}

// fakeSpeaker returns a preset error and tags its speech with its name.
type fakeSpeaker struct {
	name  string
	err   error
	calls int
}

func (f *fakeSpeaker) Speak(context.Context, inference.SpeechRequest) (inference.Speech, error) {
	f.calls++
	return inference.Speech{Provider: f.name}, f.err
}

func TestSpeaker_Speak(t *testing.T) {
	tests := []struct {
		name           string
		primaryErr     error
		wantProvider   string
		wantSecondary  int
		wantErrPresent bool
	}{
		{name: "primary succeeds", wantProvider: "primary"},
		{name: "rate limit falls back", primaryErr: &inference.ProviderError{StatusCode: 429}, wantProvider: "secondary", wantSecondary: 1},
		{name: "quota falls back", primaryErr: &inference.ProviderError{StatusCode: 403, Code: "insufficient_quota"}, wantProvider: "secondary", wantSecondary: 1},
		{name: "invalid key does not fall back", primaryErr: &inference.ProviderError{StatusCode: 401, Code: "invalid_api_key"},
			wantProvider: "primary", wantErrPresent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			primary := &fakeSpeaker{name: "primary", err: tt.primaryErr}
			secondary := &fakeSpeaker{name: "secondary"}
			got, err := NewSpeaker(primary, secondary).Speak(context.Background(), inference.SpeechRequest{Text: "facere"})
			assert.Equal(t, tt.wantErrPresent, err != nil)
			assert.Equal(t, tt.wantProvider, got.Provider)
			assert.Equal(t, 1, primary.calls)
			assert.Equal(t, tt.wantSecondary, secondary.calls)
		})
	}
}

// describedClient is a fakeClient that reports a GraderInfo.
type describedClient struct {
	fakeClient
	info inference.GraderInfo
}

func (d *describedClient) GraderInfo() inference.GraderInfo { return d.info }

func TestFallback_GraderInfo(t *testing.T) {
	primary := &describedClient{info: inference.GraderInfo{Provider: "openai", Model: "gpt-4", PromptVersion: "v1"}}
	secondary := &describedClient{info: inference.GraderInfo{Provider: "gemini", Model: "gemini-x", PromptVersion: "v1"}}
	tests := []struct {
		name   string
		client *Client
		want   inference.GraderInfo
	}{
		{name: "reports the primary", client: NewClient(primary, secondary), want: primary.info},
		{name: "a primary that can't describe itself reports nothing", client: NewClient(&fakeClient{}, secondary)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.client.GraderInfo())
		})
	}
}
