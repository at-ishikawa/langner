package server

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/bootstrap"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/pronunciation"
)

// Root pronunciation end to end against Postgres, built the way the server
// builds it: config.example.yml, the example notebooks imported into the
// content tables, the DB state repositories from bootstrap, and the Connect
// handlers. The roots played are the ones the example etymology notebook
// latin-roots-book serves (Greek "logos", Latin "capere"), read through
// GetEtymologyNotebook like the browse page reads them. Only the speech model
// is a fake, since it can't be called here.

// countingSpeaker counts generations and makes each one's audio distinct, so a
// test can tell which generation was stored. arrived, when set, holds every
// call until that many callers are generating at once.
type countingSpeaker struct {
	mu      sync.Mutex
	calls   int
	arrived *sync.WaitGroup
}

func (s *countingSpeaker) Speak(_ context.Context, req inference.SpeechRequest) (inference.Speech, error) {
	if s.arrived != nil {
		s.arrived.Done()
		s.arrived.Wait()
	}
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()
	return inference.Speech{
		Audio:    []byte(fmt.Sprintf("audio %s/%s #%d", req.Language, req.Text, n)),
		MimeType: "audio/wav", Provider: "fake", Model: "fake-tts", Voice: "v",
	}, nil
}

func (s *countingSpeaker) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// keyedSpeakers is the per-user resolver: only users in the map have a key.
type keyedSpeakers map[int64]inference.Speaker

func (k keyedSpeakers) ResolveSpeaker(_ context.Context, userID int64) (inference.Speaker, error) {
	if s, ok := k[userID]; ok {
		return s, nil
	}
	return nil, inference.ErrNoCredential
}

func TestPronunciation_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	repos := bootstrap.BuildStateRepositories(f.cfg.Notebooks, f.cfg.Quiz, f.db)

	var withKey, withoutKey int64
	require.NoError(t, f.db.Get(&withKey, `INSERT INTO users (google_sub, username) VALUES ('prn-key', 'prn-key') RETURNING id`))
	require.NoError(t, f.db.Get(&withoutKey, `INSERT INTO users (google_sub, username) VALUES ('prn-nokey', 'prn-nokey') RETURNING id`))

	// The roots, as the etymology browse page gets them.
	nb := NewNotebookHandler(f.cfg.Notebooks, f.cfg.Templates, nil, inference.StaticResolver(mock.NewClient()), repos.Note)
	nb.SetContent(notebook.NewContentRepository(f.db), nil)
	nb.SetNotebookACL(repos.ACL)
	etym, err := nb.GetEtymologyNotebook(userCtx(withKey), connect.NewRequest(&apiv1.GetEtymologyNotebookRequest{NotebookId: "latin-roots-book"}))
	require.NoError(t, err)
	languageOf := map[string]string{}
	for _, o := range etym.Msg.GetOrigins() {
		languageOf[o.GetOrigin()] = o.GetLanguage()
	}
	require.Equal(t, "Greek", languageOf["logos"])
	require.Equal(t, "Latin", languageOf["capere"])

	speaker := &countingSpeaker{}
	_, h := f.newHandler()
	h.SetPronunciationService(pronunciation.NewService(repos.Pronunciation, keyedSpeakers{withKey: speaker}))
	get := func(userID int64, language, text string) (*apiv1.GetPronunciationResponse, error) {
		res, err := h.GetPronunciation(userCtx(userID), connect.NewRequest(&apiv1.GetPronunciationRequest{Language: language, Text: text}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}

	t.Run("first play generates and stores; another user without a key gets the stored audio", func(t *testing.T) {
		first, err := get(withKey, languageOf["logos"], "logos")
		require.NoError(t, err)
		assert.Equal(t, "audio greek/logos #1", string(first.GetAudio()))
		assert.Equal(t, "audio/wav", first.GetMimeType())
		assert.Equal(t, 1, speaker.count())
		assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM pronunciation_audio WHERE language = 'greek' AND text = 'logos' AND provider = 'fake' AND model = 'fake-tts'`))

		again, err := get(withoutKey, "greek ", " logos")
		require.NoError(t, err)
		assert.Equal(t, first.GetAudio(), again.GetAudio())
		assert.Equal(t, 1, speaker.count(), "the stored audio is served with no model call")
	})

	t.Run("a root nobody played yet needs a key", func(t *testing.T) {
		_, err := get(withoutKey, languageOf["capere"], "capere")
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "add an API key in Settings")
		assert.Contains(t, err.Error(), "(Error PRN-101)")
		assert.Zero(t, f.count(t, `SELECT count(*) FROM pronunciation_audio WHERE text = 'capere'`))
	})

	t.Run("concurrent first plays store once and all return the stored audio", func(t *testing.T) {
		const players = 6
		var arrived sync.WaitGroup
		arrived.Add(players)
		racer := &countingSpeaker{arrived: &arrived}
		h.SetPronunciationService(pronunciation.NewService(repos.Pronunciation, keyedSpeakers{withKey: racer}))

		results := make([][]byte, players)
		errs := make([]error, players)
		var done sync.WaitGroup
		for i := range players {
			done.Add(1)
			go func() {
				defer done.Done()
				res, err := get(withKey, languageOf["capere"], "capere")
				errs[i] = err
				if err == nil {
					results[i] = res.GetAudio()
				}
			}()
		}
		done.Wait()

		for i := range players {
			require.NoError(t, errs[i])
			assert.Equal(t, results[0], results[i], "every player gets the one stored audio")
		}
		assert.Equal(t, players, racer.count(), "all players generated before any stored")
		assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM pronunciation_audio WHERE language = 'latin' AND text = 'capere'`))
		var stored []byte
		require.NoError(t, f.db.Get(&stored, `SELECT audio FROM pronunciation_audio WHERE language = 'latin' AND text = 'capere'`))
		assert.Equal(t, stored, results[0])
	})
}
