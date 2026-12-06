package server

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/pronunciation"
)

// mapPronunciationRepo is an in-memory pronunciation.Repository.
type mapPronunciationRepo map[string]pronunciation.Audio

func (r mapPronunciationRepo) Find(_ context.Context, language, text string) (pronunciation.Audio, bool, error) {
	a, ok := r[language+"|"+text]
	return a, ok, nil
}

func (r mapPronunciationRepo) Insert(_ context.Context, a pronunciation.Audio) error {
	if _, ok := r[a.Language+"|"+a.Text]; !ok {
		r[a.Language+"|"+a.Text] = a
	}
	return nil
}

func TestQuizHandler_GetPronunciation(t *testing.T) {
	tests := []struct {
		name        string
		speakers    inference.SpeakerResolver
		noService   bool
		req         *apiv1.GetPronunciationRequest
		wantStatus  connect.Code
		wantMessage string
	}{
		{name: "mock speaker returns a wav", speakers: inference.StaticSpeakerResolver(mock.NewSpeaker()),
			req: &apiv1.GetPronunciationRequest{Language: "Latin", Text: "facere"}},
		{name: "no key", speakers: inference.StaticSpeakerResolver(nil),
			req:        &apiv1.GetPronunciationRequest{Language: "Greek", Text: "logos"},
			wantStatus: connect.CodeFailedPrecondition, wantMessage: "Couldn't play this pronunciation. It hasn't been generated yet — add an API key in Settings to generate it. (Error PRN-101)"},
		{name: "empty text", speakers: inference.StaticSpeakerResolver(mock.NewSpeaker()),
			req:        &apiv1.GetPronunciationRequest{Language: "Latin"},
			wantStatus: connect.CodeInvalidArgument, wantMessage: "Couldn't play this pronunciation. (Error PRN-103)"},
		{name: "text too long", speakers: inference.StaticSpeakerResolver(mock.NewSpeaker()),
			req:        &apiv1.GetPronunciationRequest{Language: "Latin", Text: strings.Repeat("a", 65)},
			wantStatus: connect.CodeInvalidArgument, wantMessage: "Couldn't play this pronunciation. (Error PRN-103)"},
		{name: "no store", noService: true,
			req:        &apiv1.GetPronunciationRequest{Language: "Latin", Text: "facere"},
			wantStatus: connect.CodeInternal, wantMessage: "Couldn't play this pronunciation. (Error PRN-100)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := NewQuizHandler(nil)
			if !tt.noService {
				h.SetPronunciationService(pronunciation.NewService(mapPronunciationRepo{}, tt.speakers))
			}
			res, err := h.GetPronunciation(context.Background(), connect.NewRequest(tt.req))
			if tt.wantMessage != "" {
				require.Error(t, err)
				assert.Equal(t, tt.wantStatus, connect.CodeOf(err))
				assert.Equal(t, tt.wantMessage, err.(*connect.Error).Message())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "audio/wav", res.Msg.GetMimeType())
			assert.Equal(t, "RIFF", string(res.Msg.GetAudio()[:4]))
		})
	}
}
