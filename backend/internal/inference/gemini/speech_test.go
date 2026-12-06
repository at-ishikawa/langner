package gemini

import (
	"context"
	"encoding/base64"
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
	pcm := []byte{0x01, 0x00, 0xff, 0x7f, 0x00, 0x80}
	tests := []struct {
		name     string
		mimeType string
		wantRate int
	}{
		{name: "rate from the mime type", mimeType: "audio/L16;codec=pcm;rate=16000", wantRate: 16000},
		{name: "default 24 kHz", mimeType: "audio/L16", wantRate: 24000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath, gotKey string
			var gotBody map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotKey = r.Header.Get("x-goog-api-key")
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &gotBody)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"` + tt.mimeType +
					`","data":"` + base64.StdEncoding.EncodeToString(pcm) + `"}}]}}]}`))
			}))
			defer server.Close()

			got, err := NewSpeaker("g-key", 0, WithSpeechBaseURL(server.URL)).Speak(context.Background(),
				inference.SpeechRequest{Language: "Greek", Text: "logos"})
			require.NoError(t, err)

			assert.Equal(t, "/models/gemini-2.5-flash-preview-tts:generateContent", gotPath)
			assert.Equal(t, "g-key", gotKey)
			wantBody := map[string]any{
				"contents": []any{map[string]any{"parts": []any{map[string]any{
					"text": inference.PronunciationInstruction("Greek") + "\nThe word: logos",
				}}}},
				"generationConfig": map[string]any{
					"responseModalities": []any{"AUDIO"},
					"speechConfig": map[string]any{"voiceConfig": map[string]any{
						"prebuiltVoiceConfig": map[string]any{"voiceName": "Kore"},
					}},
				},
			}
			assert.Equal(t, wantBody, gotBody)
			assert.Equal(t, inference.Speech{
				Audio:    inference.WAVFromPCM16(pcm, tt.wantRate),
				MimeType: "audio/wav",
				Provider: "gemini",
				Model:    "gemini-2.5-flash-preview-tts",
				Voice:    "Kore",
			}, got)
		})
	}
}

func TestSpeaker_Speak_Errors(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		retries     uint
		wantCalls   int32
		wantCode    string
		wantInvalid bool
		wantErrIs   error
	}{
		{name: "invalid key is not retried", status: 400,
			body:    `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`,
			retries: 2, wantCalls: 1, wantCode: "invalid_api_key", wantInvalid: true},
		{name: "rate limit is retried", status: 429,
			body:    `{"error":{"code":429,"message":"Resource has been exhausted","status":"RESOURCE_EXHAUSTED"}}`,
			retries: 1, wantCalls: 2, wantCode: "RESOURCE_EXHAUSTED"},
		{name: "no audio is malformed and not retried", status: 200, body: `{"candidates":[]}`,
			retries: 2, wantCalls: 1, wantErrIs: inference.ErrMalformedResponse},
		{name: "bad base64 is malformed", status: 200,
			body:    `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/L16","data":"%%%"}}]}}]}`,
			retries: 0, wantCalls: 1, wantErrIs: inference.ErrMalformedResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := NewSpeaker("g-key", tt.retries, WithSpeechBaseURL(server.URL)).Speak(context.Background(),
				inference.SpeechRequest{Language: "Latin", Text: "facere"})
			require.Error(t, err)
			assert.Equal(t, tt.wantCalls, calls.Load())
			if tt.wantErrIs != nil {
				assert.ErrorIs(t, err, tt.wantErrIs)
				return
			}
			var pe *inference.ProviderError
			require.True(t, errors.As(err, &pe))
			assert.Equal(t, "gemini", pe.Provider)
			assert.Equal(t, tt.status, pe.StatusCode)
			assert.Equal(t, tt.wantCode, pe.Code)
			assert.Equal(t, tt.wantInvalid, pe.IsInvalidKey())
		})
	}
}
