package quiz

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// fakeAnswerGrades is an in-memory learning.AnswerGradeRepository.
type fakeAnswerGrades struct {
	created   []learning.AnswerGrade
	overrides []learning.AttemptRef
	undone    []learning.AttemptRef
	err       error
	found     bool
}

func (f *fakeAnswerGrades) Create(_ context.Context, g learning.AnswerGrade) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.created = append(f.created, g)
	return int64(len(f.created)), nil
}

func (f *fakeAnswerGrades) SetOverride(_ context.Context, _ int64, attempt learning.AttemptRef, _ bool, _ time.Time) (bool, error) {
	f.overrides = append(f.overrides, attempt)
	return f.found, f.err
}

func (f *fakeAnswerGrades) ClearOverride(_ context.Context, _ int64, attempt learning.AttemptRef) (bool, error) {
	f.undone = append(f.undone, attempt)
	return f.found, f.err
}

func (f *fakeAnswerGrades) FindPage(context.Context, learning.AnswerGradeQuery) ([]learning.AnswerGrade, error) {
	return nil, nil
}

// captureLogs routes the default logger to a buffer for the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestAnswerGradeOf(t *testing.T) {
	grader := inference.GraderInfo{Provider: "openai", Model: "gpt-4o-mini", PromptVersion: "v1"}
	tests := []struct {
		name string
		got  learning.AnswerGrade
		want learning.AnswerGrade
	}{
		{
			name: "Word → Meaning: the word as shown, its stored meaning and contexts",
			got: cardAnswerGrade(7, Card{
				NotebookName: "idioms", Entry: "break the ice", OriginalEntry: "break the ice", Meaning: "to make people feel relaxed",
				Contexts: []inference.Context{{Context: "She told a joke to break the ice.", ReferenceDefinition: "to make people feel relaxed"}},
			}, GradeResult{Correct: false, Reason: "too vague. Expected answer: ...", Grading: Grading{
				Answer: "to start", By: learning.GradedByModel, Reason: "too vague", Grader: grader,
			}}, notebook.QuizTypeNotebook, 41),
			want: learning.AnswerGrade{
				UserID: 7, QuizType: "standard", NotebookID: "idioms", Expression: "break the ice",
				ReferenceMeaning: "to make people feel relaxed", Contexts: []string{"She told a joke to break the ice."},
				Answer: "to start", GradedBy: "model", GraderReason: "too vague",
				Provider: "openai", Model: "gpt-4o-mini", PromptVersion: "v1", Attempt: learning.AttemptRef{LearningLogID: 41},
			},
		},
		{
			name: "Word → Sentence of a concept card: the concept's meaning",
			got: cardAnswerGrade(7, Card{NotebookName: "idioms", Entry: "cut corners", ConceptMeaning: "to save effort badly"},
				GradeResult{Correct: true, Grading: Grading{Answer: "They cut corners.", By: learning.GradedByModel, Correct: true}},
				notebook.QuizTypeSentence, 42),
			want: learning.AnswerGrade{
				UserID: 7, QuizType: "sentence", NotebookID: "idioms", Expression: "cut corners", ReferenceMeaning: "to save effort badly",
				Contexts: []string{}, Answer: "They cut corners.", GradedBy: "model", GraderCorrect: true, GradedCorrect: true,
				Attempt: learning.AttemptRef{LearningLogID: 42},
			},
		},
		{
			name: "Meaning → Word synonym accepted on retry: both answers, the grader said synonym, saved correct",
			got: reverseAnswerGrade(7, ReverseCard{
				NotebookName: "idioms", Expression: "give up", Meaning: "to stop trying", AcceptedForms: []string{"give up", "gave up"},
				Contexts: []ReverseContext{{Context: "He gave up.", MaskedContext: "He ______."}},
			}, AcceptSynonymOnRetry(GradeResult{Classification: "synonym", Grading: Grading{
				Answer: "quit", FirstAnswer: "surrender", By: learning.GradedByModel, Classification: "synonym", Reason: "close",
			}}), 43),
			want: learning.AnswerGrade{
				UserID: 7, QuizType: "reverse", NotebookID: "idioms", Expression: "give up", ReferenceMeaning: "to stop trying",
				AcceptedForms: []string{"give up", "gave up"}, Contexts: []string{"He gave up."},
				Answer: "quit", FirstAnswer: "surrender", GradedBy: "model", GraderClassification: "synonym", GraderReason: "close",
				GradedCorrect: true, Attempt: learning.AttemptRef{LearningLogID: 43},
			},
		},
		{
			name: "Roots: the origin with its language and sense, the meaning verdict",
			got: rootFamilyAnswerGrade(7, RootFamilyResult{
				Family:         RootFamily{Key: learning.RootFamilyKey{NotebookID: "roots", Origin: "facere", Language: "Latin", Sense: "make"}, Origin: "facere", Language: "Latin", Meaning: "to make"},
				MeaningCorrect: true, SortedCorrectly: false,
				meaningGrading: Grading{Answer: "to do", By: learning.GradedByModel, Correct: true},
			}, 44),
			want: learning.AnswerGrade{
				UserID: 7, QuizType: "root_family", NotebookID: "roots", Expression: "facere", OriginLanguage: "Latin", OriginSense: "make",
				ReferenceMeaning: "to make", Answer: "to do", GradedBy: "model", GraderCorrect: true, GradedCorrect: true,
				Attempt: learning.AttemptRef{RootFamilyLogID: 44},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.got)
		})
	}
}

func TestService_recordAnswerGrade(t *testing.T) {
	grade := learning.AnswerGrade{UserID: 7, QuizType: "standard", GradedBy: learning.GradedByModel, Attempt: learning.AttemptRef{LearningLogID: 41}}

	t.Run("no store records nothing", func(t *testing.T) {
		logs := captureLogs(t)
		(&Service{}).recordAnswerGrade(context.Background(), grade)
		assert.Empty(t, logs.String())
	})
	t.Run("recorded", func(t *testing.T) {
		repo := &fakeAnswerGrades{}
		s := &Service{answerGrades: repo}
		s.recordAnswerGrade(context.Background(), grade)
		assert.Equal(t, []learning.AnswerGrade{grade}, repo.created)
	})
	t.Run("a failure is logged at Error level with the attempt", func(t *testing.T) {
		logs := captureLogs(t)
		s := &Service{answerGrades: &fakeAnswerGrades{err: errors.New("connection reset")}}
		s.recordAnswerGrade(context.Background(), grade)
		assert.Contains(t, logs.String(), "level=ERROR")
		assert.Contains(t, logs.String(), `msg="answer grade not recorded"`)
		assert.Contains(t, logs.String(), "LearningLogID:41")
		assert.Contains(t, logs.String(), "connection reset")
	})
	t.Run("an attempt without id or a grade without grader is not written, and logged", func(t *testing.T) {
		for _, g := range []learning.AnswerGrade{
			{UserID: 7, GradedBy: learning.GradedByModel},
			{UserID: 7, Attempt: learning.AttemptRef{LearningLogID: 41}},
		} {
			logs := captureLogs(t)
			repo := &fakeAnswerGrades{}
			(&Service{answerGrades: repo}).recordAnswerGrade(context.Background(), g)
			assert.Empty(t, repo.created)
			assert.Contains(t, logs.String(), "level=ERROR")
		}
	})
}

func TestService_recordOverride(t *testing.T) {
	attempt := learning.AttemptRef{LearningLogID: 41}
	tests := []struct {
		name     string
		repo     *fakeAnswerGrades
		wantLogs string
	}{
		{name: "found", repo: &fakeAnswerGrades{found: true}},
		{name: "an attempt without a grade is a warning", repo: &fakeAnswerGrades{}, wantLogs: "level=WARN"},
		{name: "a failure is an error", repo: &fakeAnswerGrades{err: errors.New("timeout")}, wantLogs: "level=ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			s := &Service{answerGrades: tt.repo}
			s.recordOverride(context.Background(), 7, attempt, true)
			s.recordUndo(context.Background(), 7, attempt)
			assert.Equal(t, []learning.AttemptRef{attempt}, tt.repo.overrides)
			assert.Equal(t, []learning.AttemptRef{attempt}, tt.repo.undone)
			if tt.wantLogs == "" {
				assert.Empty(t, logs.String())
				return
			}
			require.Contains(t, logs.String(), tt.wantLogs)
			assert.Contains(t, logs.String(), "answer grade override not recorded")
			assert.Contains(t, logs.String(), "answer grade undo not recorded")
		})
	}
}
