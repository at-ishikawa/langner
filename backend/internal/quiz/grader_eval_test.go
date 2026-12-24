package quiz

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	mock_inference "github.com/at-ishikawa/langner/internal/mocks/inference"
)

func boolPtr(b bool) *bool { return &b }

func TestEvalCase_Validate(t *testing.T) {
	valid := EvalCase{QuizType: "standard", Expression: "break the ice", Meaning: "to make people feel relaxed", Answer: "a", Expected: boolPtr(true)}
	tests := []struct {
		name    string
		edit    func(c *EvalCase)
		wantErr string
	}{
		{name: "valid", edit: func(*EvalCase) {}},
		{name: "unknown quiz type", edit: func(c *EvalCase) { c.QuizType = "freeform" }, wantErr: `quiz_type "freeform" is not one of`},
		{name: "no expression", edit: func(c *EvalCase) { c.Expression = " " }, wantErr: "expression is empty"},
		{name: "no meaning", edit: func(c *EvalCase) { c.Meaning = "" }, wantErr: "meaning is empty"},
		{name: "no expected verdict", edit: func(c *EvalCase) { c.Expected = nil }, wantErr: "expected (true or false) is missing"},
		{name: "accept_synonym outside reverse", edit: func(c *EvalCase) { c.AcceptSynonym = true }, wantErr: "reverse cases only"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := valid
			tt.edit(&c)
			err := c.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// TestGradeEvalCases grades one case of every quiz type through the quizzes'
// graders: each reaches the model the way a quiz submit sends it, and the
// deterministic rules settle answers without the model.
func TestGradeEvalCases(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := mock_inference.NewMockClient(ctrl)
	cases := []EvalCase{
		{QuizType: "standard", Expression: "break the ice", Meaning: "to make people feel relaxed",
			Contexts: []string{"She told a joke to break the ice."}, Answer: "to ease tension", Expected: boolPtr(true)},
		{QuizType: "standard", Expression: "cold feet", Meaning: "nervousness before an event", Answer: "", Expected: boolPtr(false)},
		{QuizType: "reverse", Expression: "lose one's temper", Meaning: "to suddenly become angry", Answer: "lost his temper", Expected: boolPtr(true)},
		{QuizType: "reverse", Expression: "give up", Meaning: "to stop trying", Answer: "quit", AcceptSynonym: true, Expected: boolPtr(true)},
		{QuizType: "reverse", Expression: "call it a day", Meaning: "to stop working", Answer: "pack it in", Expected: boolPtr(false),
			Contexts: []string{"We called it a day at six."}, AcceptedForms: []string{"called it a day"}},
		{QuizType: "sentence", Expression: "sleep on it", Meaning: "to wait a day before deciding", Answer: "Let me sleep on it tonight.", Expected: boolPtr(true)},
		{QuizType: "root_family", Expression: "facere", Language: "Latin", Meaning: "to make, to do", Answer: "to make", Expected: boolPtr(true)},
	}

	client.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req inference.AnswerMeaningsRequest) (inference.AnswerMeaningsResponse, error) {
			require.Len(t, req.Expressions, 1)
			e := req.Expressions[0]
			switch e.Expression {
			case "break the ice":
				assert.Equal(t, "to make people feel relaxed", e.ReferenceMeaning)
				assert.Equal(t, []inference.Context{{Context: "She told a joke to break the ice.", ReferenceDefinition: "to make people feel relaxed"}}, e.Contexts)
				return inference.AnswerMeaningsResponse{Answers: []inference.AnswerMeaning{{Expression: e.Expression,
					AnswersForContext: []inference.AnswersForContext{{Correct: true, Reason: "same idea"}}}}}, nil
			case "facere (Latin root)":
				assert.Equal(t, "to make, to do", e.ReferenceMeaning)
				assert.Equal(t, "to make", e.Meaning)
				return inference.AnswerMeaningsResponse{Answers: []inference.AnswerMeaning{{Expression: e.Expression,
					AnswersForContext: []inference.AnswersForContext{{Correct: true, Reason: "core sense"}}}}}, nil
			}
			return inference.AnswerMeaningsResponse{}, fmt.Errorf("unexpected expression %q", e.Expression)
		}).Times(2)
	client.EXPECT().ValidateWordFormBatch(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, reqs []inference.ValidateWordFormRequest) ([]inference.ValidateWordFormResponse, error) {
			require.Len(t, reqs, 2, "the matcher settles the inflected placeholder form")
			assert.Equal(t, "quit", reqs[0].UserAnswer)
			assert.Equal(t, []string{"give up"}, reqs[0].AcceptedForms)
			assert.Equal(t, "We called it a day at six.", reqs[1].Context)
			assert.Equal(t, []string{"call it a day", "called it a day"}, reqs[1].AcceptedForms)
			return []inference.ValidateWordFormResponse{
				{Index: 1, Classification: inference.ClassificationSynonym, Reason: "close"},
				{Index: 0, Classification: inference.ClassificationSynonym, Reason: "close"},
			}, nil
		})
	client.EXPECT().GradeSentences(gomock.Any(), gomock.Any()).Return([]inference.GradeSentenceResponse{
		{Index: 0, Correct: true, Reason: "fits", CorrectedSentence: "Let me sleep on it tonight."},
	}, nil)

	got, err := GradeEvalCases(context.Background(), client, cases)
	require.NoError(t, err)
	require.Len(t, got, len(cases))
	verdicts := make([]bool, len(got))
	by := make([]string, len(got))
	for i, r := range got {
		verdicts[i] = r.Correct
		by[i] = r.Grading.By
	}
	assert.Equal(t, []bool{true, false, true, true, false, true, true}, verdicts)
	assert.Equal(t, []string{
		learning.GradedByModel, learning.GradedByEmptyAnswer, learning.GradedByMatcher,
		learning.GradedByModel, learning.GradedByModel, learning.GradedByModel, learning.GradedByModel,
	}, by)
	assert.Equal(t, "synonym", got[3].Classification, "a synonym on a retry is accepted, as the app does")
	assert.Equal(t, "same idea", got[0].Grading.Reason)
}

func TestGradeEvalCases_FallsBackToOneAnswerAtATime(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := mock_inference.NewMockClient(ctrl)
	cases := []EvalCase{
		{QuizType: "sentence", Expression: "sleep on it", Meaning: "to wait a day before deciding", Answer: "I will sleep on it.", Expected: boolPtr(true)},
		{QuizType: "sentence", Expression: "make do", Meaning: "to manage with little", Answer: "Make do is an idiom.", Expected: boolPtr(false)},
	}
	client.EXPECT().GradeSentences(gomock.Any(), gomock.Len(2)).Return(nil, fmt.Errorf("bad shape: %w", inference.ErrMalformedResponse))
	client.EXPECT().GradeSentences(gomock.Any(), gomock.Len(1)).Return([]inference.GradeSentenceResponse{{Index: 0, Correct: true}}, nil)
	client.EXPECT().GradeSentences(gomock.Any(), gomock.Len(1)).Return([]inference.GradeSentenceResponse{{Index: 0, Correct: false}}, nil)

	got, err := GradeEvalCases(context.Background(), client, cases)
	require.NoError(t, err)
	assert.True(t, got[0].Correct)
	assert.False(t, got[1].Correct)
}

func TestGradeEvalCases_Errors(t *testing.T) {
	t.Run("an invalid case names its position", func(t *testing.T) {
		_, err := GradeEvalCases(context.Background(), mock_inference.NewMockClient(gomock.NewController(t)),
			[]EvalCase{{QuizType: "standard", Expression: "break the ice", Meaning: "m", Expected: boolPtr(true)}, {QuizType: "standard", Expression: "x"}})
		assert.ErrorContains(t, err, `case 2 ("x"): meaning is empty`)
	})
	t.Run("a provider failure is returned", func(t *testing.T) {
		client := mock_inference.NewMockClient(gomock.NewController(t))
		client.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(inference.AnswerMeaningsResponse{}, &inference.ProviderError{Provider: "openai", StatusCode: 401})
		_, err := GradeEvalCases(context.Background(), client,
			[]EvalCase{{QuizType: "standard", Expression: "break the ice", Meaning: "m", Answer: "a", Expected: boolPtr(true)}})
		var pe *inference.ProviderError
		assert.ErrorAs(t, err, &pe)
	})
}
