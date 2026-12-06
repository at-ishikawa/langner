package gemini

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/avast/retry-go"
	"resty.dev/v3"

	"github.com/at-ishikawa/langner/internal/inference"
)

// NativeBaseURL is Gemini's native REST API. Speech is not available through
// the OpenAI-compatible endpoint the grading client uses, so the speaker calls
// "<NativeBaseURL>/models/<model>:generateContent".
const NativeBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// The text-to-speech model and voice used for pronunciations.
const (
	speechModel = "gemini-2.5-flash-preview-tts"
	speechVoice = "Kore"
	// defaultSampleRate is the rate Gemini TTS returns its raw PCM at.
	defaultSampleRate = 24000
	requestTimeout    = 60 * time.Second
)

// Speaker generates pronunciation audio with Gemini's native TTS model. It
// implements inference.Speaker.
type Speaker struct {
	httpClient       *resty.Client
	maxRetryAttempts uint
}

// SpeakerOption customizes a Speaker.
type SpeakerOption func(*resty.Client)

// WithSpeechBaseURL overrides NativeBaseURL (tests).
func WithSpeechBaseURL(baseURL string) SpeakerOption {
	return func(c *resty.Client) { c.SetBaseURL(baseURL) }
}

// NewSpeaker builds a Gemini speaker authenticated with apiKey.
func NewSpeaker(apiKey string, retryAttempts uint, opts ...SpeakerOption) *Speaker {
	client := resty.New()
	client.SetBaseURL(NativeBaseURL)
	client.SetTimeout(requestTimeout)
	client.SetHeader("x-goog-api-key", apiKey)
	client.SetHeader("Content-Type", "application/json")
	for _, opt := range opts {
		opt(client)
	}
	return &Speaker{httpClient: client, maxRetryAttempts: retryAttempts}
}

type part struct {
	Text       string      `json:"text,omitempty"`
	InlineData *inlineData `json:"inlineData,omitempty"`
}

type inlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type content struct {
	Parts []part `json:"parts"`
}

type generateRequest struct {
	Contents         []content        `json:"contents"`
	GenerationConfig generationConfig `json:"generationConfig"`
}

type generationConfig struct {
	ResponseModalities []string     `json:"responseModalities"`
	SpeechConfig       speechConfig `json:"speechConfig"`
}

type speechConfig struct {
	VoiceConfig struct {
		PrebuiltVoiceConfig struct {
			VoiceName string `json:"voiceName"`
		} `json:"prebuiltVoiceConfig"`
	} `json:"voiceConfig"`
}

type generateResponse struct {
	Candidates []struct {
		Content content `json:"content"`
	} `json:"candidates"`
}

// errorResponse is Gemini's native error body.
type errorResponse struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// Speak returns the word spoken as WAV: Gemini returns raw 16-bit PCM, which is
// wrapped in a WAV header so browsers can play it.
func (s *Speaker) Speak(ctx context.Context, req inference.SpeechRequest) (inference.Speech, error) {
	var audio []byte
	if err := retry.Do(
		func() error {
			got, err := s.speak(ctx, req)
			if err != nil {
				if !isRetryable(err) {
					return retry.Unrecoverable(err)
				}
				return err
			}
			audio = got
			return nil
		},
		retry.Context(ctx),
		retry.Attempts(s.maxRetryAttempts+1),
		retry.DelayType(func(n uint, err error, config *retry.Config) time.Duration {
			return retry.BackOffDelay(n, err, config)
		}),
		retry.LastErrorOnly(true),
	); err != nil {
		return inference.Speech{}, err
	}
	return inference.Speech{
		Audio:    audio,
		MimeType: "audio/wav",
		Provider: inference.ProviderGemini,
		Model:    speechModel,
		Voice:    speechVoice,
	}, nil
}

func (s *Speaker) speak(ctx context.Context, req inference.SpeechRequest) ([]byte, error) {
	body := generateRequest{
		Contents: []content{{Parts: []part{{
			Text: inference.PronunciationInstruction(req.Language) + "\nThe word: " + req.Text,
		}}}},
		GenerationConfig: generationConfig{ResponseModalities: []string{"AUDIO"}},
	}
	body.GenerationConfig.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName = speechVoice

	response, err := s.httpClient.R().
		SetContext(ctx).
		SetBody(body).
		SetResult(&generateResponse{}).
		Post("/models/" + speechModel + ":generateContent")
	if err != nil {
		return nil, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return nil, providerError(response.StatusCode(), response.String())
	}
	parsed := response.Result().(*generateResponse)
	if parsed == nil || len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 ||
		parsed.Candidates[0].Content.Parts[0].InlineData == nil {
		return nil, fmt.Errorf("no audio in gemini response: %w", inference.ErrMalformedResponse)
	}
	data := parsed.Candidates[0].Content.Parts[0].InlineData
	pcm, err := base64.StdEncoding.DecodeString(data.Data)
	if err != nil || len(pcm) == 0 {
		return nil, fmt.Errorf("decode gemini audio: %w", errors.Join(inference.ErrMalformedResponse, err))
	}
	return inference.WAVFromPCM16(pcm, sampleRate(data.MimeType)), nil
}

// sampleRate reads the "rate=" parameter of a mime type such as
// "audio/L16;codec=pcm;rate=24000", defaulting to Gemini's 24 kHz.
func sampleRate(mimeType string) int {
	for _, param := range strings.Split(mimeType, ";") {
		value, ok := strings.CutPrefix(strings.TrimSpace(param), "rate=")
		if !ok {
			continue
		}
		if rate, err := strconv.Atoi(value); err == nil && rate > 0 {
			return rate
		}
	}
	return defaultSampleRate
}

// providerError builds a typed *inference.ProviderError from a native Gemini
// error. Gemini reports a bad key as 400 INVALID_ARGUMENT ("API key not
// valid"), so that case is coded "invalid_api_key" like OpenAI's.
func providerError(statusCode int, body string) *inference.ProviderError {
	pe := &inference.ProviderError{Provider: inference.ProviderGemini, StatusCode: statusCode, Message: body}
	var parsed errorResponse
	if err := json.Unmarshal([]byte(body), &parsed); err == nil {
		pe.Code = parsed.Error.Status
		if parsed.Error.Message != "" {
			pe.Message = parsed.Error.Message
		}
	}
	if (statusCode == 400 || statusCode == 403) && strings.Contains(strings.ToLower(pe.Message), "api key") {
		pe.Code = "invalid_api_key"
	}
	return pe
}

// isRetryable retries transient failures only: a 5xx or a rate-limit 429.
// A bad key, a bad request or a malformed response fails the same way again.
func isRetryable(err error) bool {
	var pe *inference.ProviderError
	if errors.As(err, &pe) {
		return pe.StatusCode >= 500 || pe.StatusCode == 429
	}
	return !errors.Is(err, inference.ErrMalformedResponse)
}
