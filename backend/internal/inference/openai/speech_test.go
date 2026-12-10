package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/inference"
)

func TestSpeaker_Speak(t *testing.T) {
	mp3 := []byte("ID3-fake-mp3-bytes")
	var gotPath, gotAuth string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(mp3)
	}))
	defer server.Close()

	got, err := NewSpeaker("sk-test", 0, WithBaseURL(server.URL)).Speak(context.Background(),
		inference.SpeechRequest{Language: "Latin", Text: "facere"})
	require.NoError(t, err)

	assert.Equal(t, "/audio/speech", gotPath)
	assert.Equal(t, "Bearer sk-test", gotAuth)
	assert.Equal(t, "gpt-4o-mini-tts", gotBody["model"])
	assert.Equal(t, "alloy", gotBody["voice"])
	assert.Equal(t, "facere", gotBody["input"])
	assert.Equal(t, "mp3", gotBody["response_format"])
	assert.Equal(t, inference.PronunciationInstruction("Latin"), gotBody["instructions"])
	assert.Equal(t, inference.Speech{
		Audio: mp3, MimeType: "audio/mpeg", Provider: "openai", Model: "gpt-4o-mini-tts", Voice: "alloy",
	}, got)
}

func TestSpeaker_Speak_Errors(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		retries     uint
		wantCalls   int32
		wantQuota   bool
		wantInvalid bool
		wantStatus  int
	}{
		{name: "quota is not retried", status: 429, body: `{"error":{"code":"insufficient_quota","message":"out of credits"}}`,
			retries: 2, wantCalls: 1, wantQuota: true, wantStatus: 429},
		{name: "invalid key is not retried", status: 401, body: `{"error":{"code":"invalid_api_key","message":"bad key"}}`,
			retries: 2, wantCalls: 1, wantInvalid: true, wantStatus: 401},
		{name: "server error is retried", status: 500, body: `{"error":{"message":"boom"}}`,
			retries: 1, wantCalls: 2, wantStatus: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := NewSpeaker("sk-test", tt.retries, WithBaseURL(server.URL)).Speak(context.Background(),
				inference.SpeechRequest{Language: "Greek", Text: "logos"})
			require.Error(t, err)
			var pe *inference.ProviderError
			require.True(t, errors.As(err, &pe))
			assert.Equal(t, tt.wantStatus, pe.StatusCode)
			assert.Equal(t, tt.wantQuota, pe.IsQuota())
			assert.Equal(t, tt.wantInvalid, pe.IsInvalidKey())
			assert.Equal(t, tt.wantCalls, calls.Load())
		})
	}

	t.Run("empty body is malformed", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		defer server.Close()
		_, err := NewSpeaker("sk-test", 0, WithBaseURL(server.URL)).Speak(context.Background(),
			inference.SpeechRequest{Language: "Latin", Text: "scribere"})
		assert.ErrorIs(t, err, inference.ErrMalformedResponse)
	})
}
