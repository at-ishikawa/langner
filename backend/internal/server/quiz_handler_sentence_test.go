package server

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	mock_learning "github.com/at-ishikawa/langner/internal/mocks/learning"
	"github.com/at-ishikawa/langner/internal/quiz"
	"github.com/at-ishikawa/langner/internal/testutil"
)

// TestSentenceGradeError pins what the learner sees when sentences can't be
// graded: a plain message with the SNT code of the cause, under the Connect
// status the other quizzes use for it — never the provider's detail.
func TestSentenceGradeError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus connect.Code
		wantMsg    string
	}{
		{"no key", fmt.Errorf("resolve: %w", inference.ErrNoCredential), connect.CodeFailedPrecondition,
			"Couldn't check your sentences. Add an LLM API key in Settings to grade answers. (Error SNT-103)"},
		{"no credits", fmt.Errorf("grade sentences: %w", &inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota", Message: "secret detail"}), connect.CodeResourceExhausted,
			"Couldn't check your sentences. Your API key has no remaining credits — update it in Settings. (Error SNT-104)"},
		{"invalid key", &inference.ProviderError{Provider: "gemini", StatusCode: 401, Code: "invalid_api_key"}, connect.CodeUnauthenticated,
			"Couldn't check your sentences. Your API key was rejected — update it in Settings. (Error SNT-105)"},
		{"outage", errors.New("connection reset by peer"), connect.CodeInternal,
			"Couldn't check your sentences. Checking them failed — try again in a moment. (Error SNT-102)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sentenceGradeError(context.Background(), tt.err)
			assert.Equal(t, tt.wantStatus, got.Code())
			assert.Equal(t, tt.wantMsg, got.Message())

			// A Relearn Word → Sentence card's failure carries the same code.
			coded := apperr.Errorf(sentenceGradeErrorCode(tt.err), "grade relearn sentence: %w", tt.err)
			relearn := relearnGradeError(context.Background(), coded)
			assert.Equal(t, tt.wantStatus, relearn.Code())
			assert.Equal(t, tt.wantMsg, relearn.Message())
		})
	}

	// Every other Relearn card keeps the uncoded mapping.
	other := relearnGradeError(context.Background(), fmt.Errorf("grade: %w", inference.ErrNoCredential))
	assert.Equal(t, mapGradeError(fmt.Errorf("grade: %w", inference.ErrNoCredential)).Message(), other.Message())
}

// TestBatchSubmitSentenceAnswers_SaveFailureIsReportedOnTheAnswer pins that an
// answer whose save fails comes back with its SNT-106 message while the other
// answers of the batch are still saved and graded — the batch isn't failed,
// so a retry never saves the others twice.
func TestBatchSubmitSentenceAnswers_SaveFailureIsReportedOnTheAnswer(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo := mock_learning.NewMockLearningRepository(ctrl)
	gomock.InOrder(
		repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("connection reset")),
		repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil),
	)
	learningDir := t.TempDir()
	svc := quiz.NewService(config.NotebooksConfig{LearningNotesDirectory: learningDir},
		inference.StaticResolver(mock.NewClient()), map[string]rapidapi.Response{}, repo, config.QuizConfig{})
	h := NewQuizHandler(svc)
	first, second := int64(sentenceSessionIDBase+1), int64(sentenceSessionIDBase+2)
	h.sentenceStore[first] = quiz.Card{NotebookName: "idioms", StoryTitle: "flashcards", Entry: "break the ice", Meaning: "to make people feel relaxed"}
	h.sentenceStore[second] = quiz.Card{NotebookName: "idioms", StoryTitle: "flashcards", Entry: "call it a day", Meaning: "to stop working"}

	res, err := h.BatchSubmitSentenceAnswers(testutil.WithTestUser(context.Background(), 1), connect.NewRequest(&apiv1.BatchSubmitSentenceAnswersRequest{
		Answers: []*apiv1.SubmitSentenceAnswerRequest{
			{NoteId: first, Sentence: "She told a joke to break the ice."},
			{NoteId: second, Sentence: "We were tired, so we decided to call it a day."},
		},
	}))
	require.NoError(t, err)
	got := res.Msg.GetResponses()
	require.Len(t, got, 2)
	assert.Equal(t, "This answer wasn't saved. (Error SNT-106)", got[0].GetError())
	assert.Empty(t, got[1].GetError())
	assert.True(t, got[1].GetCorrect())
	assert.Equal(t, "We were tired, so we decided to call it a day.", got[1].GetCorrectedSentence())
}
