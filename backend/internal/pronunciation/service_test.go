package pronunciation

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/inference"
)

// memoryRepo is an in-memory Repository with the same insert-if-absent rule as
// the database.
type memoryRepo struct {
	mu        sync.Mutex
	rows      map[[2]string]Audio
	findErr   error
	insertErr error
}

func newMemoryRepo() *memoryRepo { return &memoryRepo{rows: map[[2]string]Audio{}} }

func (r *memoryRepo) Find(_ context.Context, language, text string) (Audio, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.findErr != nil {
		return Audio{}, false, r.findErr
	}
	a, ok := r.rows[[2]string{language, text}]
	return a, ok, nil
}

func (r *memoryRepo) Insert(_ context.Context, a Audio) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.insertErr != nil {
		return r.insertErr
	}
	key := [2]string{a.Language, a.Text}
	if _, ok := r.rows[key]; !ok {
		r.rows[key] = a
	}
	return nil
}

// spySpeaker records every request and answers with err or a fixed speech.
type spySpeaker struct {
	mu   sync.Mutex
	reqs []inference.SpeechRequest
	err  error
}

func (s *spySpeaker) Speak(_ context.Context, req inference.SpeechRequest) (inference.Speech, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	if s.err != nil {
		return inference.Speech{}, s.err
	}
	return inference.Speech{Audio: []byte("audio:" + req.Text), MimeType: "audio/wav", Provider: "fake", Model: "fake-tts", Voice: "v"}, nil
}

// perUserSpeakers gives each user id its own speaker; a missing user has no key.
type perUserSpeakers map[int64]inference.Speaker

func (p perUserSpeakers) ResolveSpeaker(_ context.Context, userID int64) (inference.Speaker, error) {
	s, ok := p[userID]
	if !ok {
		return nil, inference.ErrNoCredential
	}
	return s, nil
}

func TestService_Get_GeneratesOnceAndShares(t *testing.T) {
	repo := newMemoryRepo()
	first := &spySpeaker{}
	svc := NewService(repo, perUserSpeakers{1: first})

	got, err := svc.Get(context.Background(), 1, " Latin ", "facere ")
	require.NoError(t, err)
	assert.Equal(t, []inference.SpeechRequest{{Language: "latin", Text: "facere"}}, first.reqs)
	assert.Equal(t, Audio{Language: "latin", Text: "facere", MimeType: "audio/wav", Data: []byte("audio:facere"),
		Provider: "fake", Model: "fake-tts", Voice: "v"}, got)

	// User 2 has no key: the stored audio is still served, and nobody's
	// speaker is called again.
	again, err := svc.Get(context.Background(), 2, "LATIN", "facere")
	require.NoError(t, err)
	assert.Equal(t, got, again)
	assert.Len(t, first.reqs, 1, "a stored pronunciation must not be generated again")
}

func TestService_Get_NFCSharesOneKey(t *testing.T) {
	repo := newMemoryRepo()
	speaker := &spySpeaker{}
	svc := NewService(repo, perUserSpeakers{1: speaker})

	_, err := svc.Get(context.Background(), 1, "Greek", "λόγος") // precomposed ό
	require.NoError(t, err)
	_, err = svc.Get(context.Background(), 1, "Greek", "λόγος") // o + combining acute
	require.NoError(t, err)
	assert.Len(t, speaker.reqs, 1)
}

func TestService_Get_Errors(t *testing.T) {
	quota := &inference.ProviderError{StatusCode: 429, Code: "insufficient_quota"}
	badKey := &inference.ProviderError{StatusCode: 401, Code: "invalid_api_key"}
	tests := []struct {
		name     string
		language string
		text     string
		repo     func() *memoryRepo
		speakers perUserSpeakers
		wantCode apperr.Code
	}{
		{name: "no key and nothing stored", language: "Latin", text: "scribere", speakers: perUserSpeakers{}, wantCode: apperr.PronunciationNoKey},
		{name: "blank text", language: "Latin", text: "   ", speakers: perUserSpeakers{1: &spySpeaker{}}, wantCode: apperr.PronunciationInvalidRequest},
		{name: "text too long", language: "Latin", text: strings.Repeat("a", MaxTextLength+1), speakers: perUserSpeakers{1: &spySpeaker{}}, wantCode: apperr.PronunciationInvalidRequest},
		{name: "language too long", language: strings.Repeat("l", MaxLanguageLength+1), text: "logos", speakers: perUserSpeakers{1: &spySpeaker{}}, wantCode: apperr.PronunciationInvalidRequest},
		{name: "provider outage", language: "Greek", text: "logos", speakers: perUserSpeakers{1: &spySpeaker{err: errors.New("connection reset")}}, wantCode: apperr.PronunciationGenerationFailed},
		{name: "no credits", language: "Greek", text: "logos", speakers: perUserSpeakers{1: &spySpeaker{err: quota}}, wantCode: apperr.PronunciationKeyNoCredits},
		{name: "rejected key", language: "Greek", text: "logos", speakers: perUserSpeakers{1: &spySpeaker{err: badKey}}, wantCode: apperr.PronunciationKeyInvalid},
		{name: "read fails", language: "Latin", text: "facere", speakers: perUserSpeakers{1: &spySpeaker{}},
			repo: func() *memoryRepo { r := newMemoryRepo(); r.findErr = errors.New("db down"); return r }, wantCode: apperr.PronunciationStorageFailed},
		{name: "store fails", language: "Latin", text: "facere", speakers: perUserSpeakers{1: &spySpeaker{}},
			repo: func() *memoryRepo { r := newMemoryRepo(); r.insertErr = errors.New("db down"); return r }, wantCode: apperr.PronunciationStorageFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMemoryRepo()
			if tt.repo != nil {
				repo = tt.repo()
			}
			_, err := NewService(repo, tt.speakers).Get(context.Background(), 1, tt.language, tt.text)
			require.Error(t, err)
			assert.Equal(t, tt.wantCode, apperr.CodeOf(err))
		})
	}
}
