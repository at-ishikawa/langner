package quiz

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	mock_inference "github.com/at-ishikawa/langner/internal/mocks/inference"
	"github.com/at-ishikawa/langner/internal/notebook"
)

func TestSentenceDue(t *testing.T) {
	now := time.Now()
	ago := func(days int) notebook.Date { return notebook.NewDate(now.Add(-time.Duration(days) * 24 * time.Hour)) }
	standardOK := notebook.LearningRecord{Status: notebook.LearnedStatusUnderstood, LearnedAt: ago(10), QuizType: string(notebook.QuizTypeNotebook), IntervalDays: 30, Quality: 4}
	standardMiss := notebook.LearningRecord{Status: notebook.LearnedStatusMisunderstood, LearnedAt: ago(1), QuizType: string(notebook.QuizTypeNotebook), Quality: 1}
	freeformOK := notebook.LearningRecord{Status: notebook.LearnedStatusCanBeUsed, LearnedAt: ago(1), QuizType: string(notebook.QuizTypeFreeform), IntervalDays: 3, Quality: 4}
	sentenceOK := notebook.LearningRecord{Status: notebook.LearnedStatusUnderstood, LearnedAt: ago(1), QuizType: string(notebook.QuizTypeSentence), IntervalDays: 7, Quality: 4}
	sentenceOld := notebook.LearningRecord{Status: notebook.LearnedStatusUnderstood, LearnedAt: ago(9), QuizType: string(notebook.QuizTypeSentence), IntervalDays: 7, Quality: 4}
	sentenceMiss := notebook.LearningRecord{Status: notebook.LearnedStatusMisunderstood, LearnedAt: ago(1), QuizType: string(notebook.QuizTypeSentence), Quality: 1}

	card := Card{ID: "idioms-break-the-ice", NotebookName: "idioms", Entry: "break the ice"}
	histories := func(expr notebook.LearningHistoryExpression) []notebook.LearningHistory {
		return []notebook.LearningHistory{{
			Metadata:    notebook.LearningHistoryMetadata{NotebookID: "idioms", Title: "flashcards", Type: "flashcard"},
			Expressions: []notebook.LearningHistoryExpression{expr},
		}}
	}
	tests := []struct {
		name string
		expr notebook.LearningHistoryExpression
		card Card
		want bool
	}{
		{"never answered", notebook.LearningHistoryExpression{}, card, false},
		{"Word → Meaning only missed", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{standardMiss}}, card, false},
		{"freeform success does not count", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{freeformOK}}, card, false},
		{"Word → Meaning passed once, no sentence yet", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{standardMiss, standardOK}}, card, true},
		{"sentence correct, inside its interval", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{standardOK}, SentenceLogs: []notebook.LearningRecord{sentenceOK}}, card, false},
		{"sentence correct, interval elapsed", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{standardOK}, SentenceLogs: []notebook.LearningRecord{sentenceOld}}, card, true},
		{"sentence missed", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{standardOK}, SentenceLogs: []notebook.LearningRecord{sentenceMiss}}, card, true},
		{"excluded from Word → Sentence", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{standardOK},
			SkippedAt: notebook.SkippedAtMap{string(notebook.QuizTypeSentence): now.Format(time.RFC3339)}}, card, false},
		{"excluded from another mode only", notebook.LearningHistoryExpression{ID: card.ID, LearnedLogs: []notebook.LearningRecord{standardOK},
			SkippedAt: notebook.SkippedAtMap{string(notebook.QuizTypeReverse): now.Format(time.RFC3339)}}, card, true},
		{"legacy id-less entry found by name", notebook.LearningHistoryExpression{Expression: "break the ice", LearnedLogs: []notebook.LearningRecord{standardOK}}, card, true},
		{"concept card reads the head's series", notebook.LearningHistoryExpression{Expression: "cardiology", LearnedLogs: []notebook.LearningRecord{standardOK}},
			Card{ID: "member-id", Entry: "cardiologist", ConceptHead: "cardiology"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sentenceDue(notebook.NewExpressionIndex(histories(tt.expr)), tt.card))
		})
	}
}

func TestSentenceReviewCounts(t *testing.T) {
	set := func(keys ...string) map[string]struct{} {
		m := map[string]struct{}{}
		for _, k := range keys {
			m[k] = struct{}{}
		}
		return m
	}
	got := sentenceReviewCounts(set("a", "b", "c", "d"), set("a", "x"), set("b", "a"))
	assert.Equal(t, SentenceReviewCounts{Due: 4, WithoutStandard: 3, WithoutReverse: 2, WithoutBoth: 2}, got)
	assert.Equal(t, SentenceReviewCounts{}, sentenceReviewCounts(set(), set("a"), set("a")))
}

func TestService_GradeSentenceAnswerBatch(t *testing.T) {
	cards := []Card{
		{Entry: "break the ice", Meaning: "to make people feel relaxed"},
		{Entry: "lose one's temper", Meaning: "to suddenly become angry"},
		{Entry: "cut corners", ConceptMeaning: "to do something badly to save time"},
	}

	t.Run("one request for the non-empty sentences; results in input order", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := mock_inference.NewMockClient(ctrl)
		client.EXPECT().GradeSentences(gomock.Any(), []inference.GradeSentenceRequest{
			{Word: "break the ice", Meaning: "to make people feel relaxed", Sentence: "she broke the ice with a joke", ResponseTimeMs: 100},
			{Word: "cut corners", Meaning: "to do something badly to save time", Sentence: "Cut corners is an idiom.", ResponseTimeMs: 300},
		}).Return([]inference.GradeSentenceResponse{
			{Index: 0, Correct: true, Reason: " You ease tension. ", CorrectedSentence: "She broke the ice with a joke.", GrammarNote: "Capitalize the first word.", Quality: 9},
			{Index: 1, Correct: false, Reason: "You talk about the idiom.", Quality: 4},
		}, nil)
		svc := newTestService(t, client)

		got, err := svc.GradeSentenceAnswerBatch(context.Background(), 1, cards,
			[]string{" she broke the ice with a joke ", "   ", "Cut corners is an idiom."}, []int64{100, 200, 300})
		require.NoError(t, err)
		assert.Equal(t, []GradeResult{
			{Correct: true, Reason: "You ease tension.", Quality: 5, CorrectedSentence: "She broke the ice with a joke.", GrammarNote: "Capitalize the first word.",
				Grading: Grading{Answer: "she broke the ice with a joke", By: learning.GradedByModel, Correct: true, Reason: "You ease tension."}},
			emptyAnswerGrade("   "),
			{Correct: false, Reason: "You talk about the idiom.", Quality: 1, CorrectedSentence: "Cut corners is an idiom.",
				Grading: Grading{Answer: "Cut corners is an idiom.", By: learning.GradedByModel, Reason: "You talk about the idiom."}},
		}, got)
	})

	t.Run("every sentence empty: no model call", func(t *testing.T) {
		svc := newTestService(t, mock_inference.NewMockClient(gomock.NewController(t)))
		got, err := svc.GradeSentenceAnswerBatch(context.Background(), 1, cards[:1], []string{""}, []int64{0})
		require.NoError(t, err)
		assert.Equal(t, []GradeResult{emptyAnswerGrade("")}, got)
	})

	t.Run("a short response is malformed", func(t *testing.T) {
		client := mock_inference.NewMockClient(gomock.NewController(t))
		client.EXPECT().GradeSentences(gomock.Any(), gomock.Any()).Return([]inference.GradeSentenceResponse{{Index: 0, Correct: true}}, nil)
		_, err := newTestService(t, client).GradeSentenceAnswerBatch(context.Background(), 1, cards[:2],
			[]string{"one sentence here", "another sentence here"}, []int64{0, 0})
		assert.ErrorIs(t, err, inference.ErrMalformedResponse)
	})

	t.Run("a provider failure is returned as is", func(t *testing.T) {
		quota := &inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota"}
		client := mock_inference.NewMockClient(gomock.NewController(t))
		client.EXPECT().GradeSentences(gomock.Any(), gomock.Any()).Return(nil, quota)
		_, err := newTestService(t, client).GradeSentenceAnswer(context.Background(), 1, cards[0], "a sentence with break the ice", 0)
		var pe *inference.ProviderError
		require.True(t, errors.As(err, &pe))
		assert.True(t, pe.IsQuota())
	})

	t.Run("no credential", func(t *testing.T) {
		svc := newTestService(t, nil)
		_, err := svc.GradeSentenceAnswer(context.Background(), 1, cards[0], "a sentence with break the ice", 0)
		assert.ErrorIs(t, err, inference.ErrNoCredential)
	})
}
