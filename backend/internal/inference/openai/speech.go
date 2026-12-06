package openai

import (
	"context"
	"fmt"
	"time"

	"github.com/avast/retry-go"
	"resty.dev/v3"

	"github.com/at-ishikawa/langner/internal/inference"
)

// The text-to-speech model and voice used for pronunciations. They are fixed
// (not the user's chat model): the stored audio records them.
const (
	speechModel = "gpt-4o-mini-tts"
	speechVoice = "alloy"
)

// Speaker generates pronunciation audio with OpenAI's speech endpoint
// (POST <baseURL>/audio/speech). It implements inference.Speaker.
type Speaker struct {
	httpClient       *resty.Client
	maxRetryAttempts uint
}

// NewSpeaker builds an OpenAI speaker. WithBaseURL / WithTimeout apply as for
// NewClient.
func NewSpeaker(apiKey string, retryAttempts uint, opts ...Option) *Speaker {
	cfg := options{baseURL: DefaultBaseURL, timeout: requestTimeout}
	for _, opt := range opts {
		opt(&cfg)
	}
	client := resty.New()
	client.SetBaseURL(cfg.baseURL)
	client.SetTimeout(cfg.timeout)
	client.SetHeader("Authorization", "Bearer "+apiKey)
	client.SetHeader("Content-Type", "application/json")
	return &Speaker{httpClient: client, maxRetryAttempts: retryAttempts}
}

type speechRequest struct {
	Model          string `json:"model"`
	Voice          string `json:"voice"`
	Input          string `json:"input"`
	Instructions   string `json:"instructions"`
	ResponseFormat string `json:"response_format"`
}

// Speak returns the word spoken as MP3, retrying transient failures like the
// grading calls do.
func (s *Speaker) Speak(ctx context.Context, req inference.SpeechRequest) (inference.Speech, error) {
	var audio []byte
	if err := retry.Do(
		func() error {
			got, err := s.speak(ctx, req)
			if err != nil {
				if !isRetryableError(err) {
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
		MimeType: "audio/mpeg",
		Provider: inference.ProviderOpenAI,
		Model:    speechModel,
		Voice:    speechVoice,
	}, nil
}

func (s *Speaker) speak(ctx context.Context, req inference.SpeechRequest) ([]byte, error) {
	response, err := s.httpClient.R().
		SetContext(ctx).
		SetBody(speechRequest{
			Model:          speechModel,
			Voice:          speechVoice,
			Input:          req.Text,
			Instructions:   inference.PronunciationInstruction(req.Language),
			ResponseFormat: "mp3",
		}).
		Post("/audio/speech")
	if err != nil {
		return nil, fmt.Errorf("httpClient.Post > %w", err)
	}
	if response.IsError() {
		return nil, providerError(response.StatusCode(), response.String())
	}
	audio := response.Bytes()
	if len(audio) == 0 {
		return nil, fmt.Errorf("empty speech response: %w", inference.ErrMalformedResponse)
	}
	return audio, nil
}
