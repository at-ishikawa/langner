package pronunciation

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/inference"
)

// Length caps on a request, in characters. A root is one short word; the caps
// stop arbitrary text from being sent to a speech model and stored.
const (
	MaxLanguageLength = 32
	MaxTextLength     = 64
)

// Service returns a root's pronunciation, generating and storing it on the
// first request.
type Service struct {
	repo     Repository
	speakers inference.SpeakerResolver
}

// NewService builds the service over the shared store and the per-user speech
// generators.
func NewService(repo Repository, speakers inference.SpeakerResolver) *Service {
	return &Service{repo: repo, speakers: speakers}
}

// Get returns the pronunciation of text in language. A stored one is returned
// as is, whoever asks. Otherwise the audio is generated with userID's own key,
// stored, and the stored row re-read — so when two first requests race, both
// return the one row that was kept. Every failure carries a PRN code.
func (s *Service) Get(ctx context.Context, userID int64, language, text string) (Audio, error) {
	language, text = NormalizeKey(language, text)
	if text == "" || utf8.RuneCountInString(text) > MaxTextLength || utf8.RuneCountInString(language) > MaxLanguageLength {
		return Audio{}, apperr.Errorf(apperr.PronunciationInvalidRequest, "invalid pronunciation request: language %q, text %q", language, text)
	}

	stored, found, err := s.repo.Find(ctx, language, text)
	if err != nil {
		return Audio{}, apperr.Errorf(apperr.PronunciationStorageFailed, "find stored pronunciation: %w", err)
	}
	if found {
		return stored, nil
	}

	speaker, err := s.speakers.ResolveSpeaker(ctx, userID)
	if errors.Is(err, inference.ErrNoCredential) {
		return Audio{}, apperr.Errorf(apperr.PronunciationNoKey, "generate pronunciation of %q (%s) for user %d: %w", text, language, userID, err)
	}
	if err != nil {
		return Audio{}, apperr.Errorf(apperr.PronunciationFailed, "resolve speaker for user %d: %w", userID, err)
	}
	speech, err := speaker.Speak(ctx, inference.SpeechRequest{Language: language, Text: text})
	if err != nil {
		return Audio{}, apperr.Errorf(generationCode(err), "generate pronunciation of %q (%s): %w", text, language, err)
	}

	if err := s.repo.Insert(ctx, Audio{
		Language: language,
		Text:     text,
		MimeType: speech.MimeType,
		Data:     speech.Audio,
		Provider: speech.Provider,
		Model:    speech.Model,
		Voice:    speech.Voice,
	}); err != nil {
		return Audio{}, apperr.Errorf(apperr.PronunciationStorageFailed, "store pronunciation: %w", err)
	}
	stored, found, err = s.repo.Find(ctx, language, text)
	if err != nil {
		return Audio{}, apperr.Errorf(apperr.PronunciationStorageFailed, "re-read stored pronunciation: %w", err)
	}
	if !found {
		return Audio{}, apperr.Errorf(apperr.PronunciationStorageFailed, "pronunciation of %q (%s) missing right after it was stored", text, language)
	}
	return stored, nil
}

// generationCode names a provider failure the learner can act on (no credits,
// a rejected key) and files the rest as a failed generation.
func generationCode(err error) apperr.Code {
	var pe *inference.ProviderError
	if errors.As(err, &pe) {
		if pe.IsQuota() {
			return apperr.PronunciationKeyNoCredits
		}
		if pe.IsInvalidKey() {
			return apperr.PronunciationKeyInvalid
		}
	}
	return apperr.PronunciationGenerationFailed
}
