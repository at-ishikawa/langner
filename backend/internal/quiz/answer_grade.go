package quiz

import (
	"context"
	"log/slog"
	"time"

	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// Every graded answer of the normal quizzes — Word → Meaning, Meaning → Word,
// Word → Sentence and a Roots round's typed meanings — is recorded in
// answer_grades where its attempt is saved, linked to that attempt. Mark as
// correct / incorrect and Undo update the attempt's grade. Relearn saves no
// attempt, so it records nothing.
//
// Recording never fails the save: the attempt row is the learner's schedule
// and the source of truth, while the grade is evaluation data. A recording
// failure is logged at Error level with the attempt id, so it is never silent.

// SetAnswerGradeRepository installs the store of graded answers. Nil (no
// database) records nothing.
func (s *Service) SetAnswerGradeRepository(repo learning.AnswerGradeRepository) {
	s.answerGrades = repo
}

// answerQuizType is the answer_grades quiz type of a word attempt saved under
// quizType.
func answerQuizType(quizType notebook.QuizType) string {
	switch quizType {
	case notebook.QuizTypeReverse:
		return learning.AnswerQuizReverse
	case notebook.QuizTypeSentence:
		return learning.AnswerQuizSentence
	}
	return learning.AnswerQuizStandard
}

// withGrading copies how the answer was graded and the verdict it was saved
// with into g.
func withGrading(g learning.AnswerGrade, result GradeResult) learning.AnswerGrade {
	gr := result.Grading
	g.Answer, g.FirstAnswer = gr.Answer, gr.FirstAnswer
	g.GradedBy, g.GraderCorrect, g.GraderClassification, g.GraderReason = gr.By, gr.Correct, gr.Classification, gr.Reason
	g.Provider, g.Model, g.PromptVersion = gr.Grader.Provider, gr.Grader.Model, gr.Grader.PromptVersion
	g.GradedCorrect = result.Correct
	return g
}

// cardAnswerGrade is the grade of a Word → Meaning or Word → Sentence answer
// to card, saved as attemptID. The item is the word as the card shows it.
func cardAnswerGrade(userID int64, card Card, result GradeResult, quizType notebook.QuizType, attemptID int64) learning.AnswerGrade {
	contexts := make([]string, 0, len(card.Contexts))
	for _, c := range card.Contexts {
		contexts = append(contexts, c.Context)
	}
	return withGrading(learning.AnswerGrade{
		UserID: userID, QuizType: answerQuizType(quizType), NotebookID: card.NotebookName,
		Expression: card.Entry, ReferenceMeaning: card.referenceMeaning(), Contexts: contexts,
		Attempt: learning.AttemptRef{LearningLogID: attemptID},
	}, result)
}

// reverseAnswerGrade is the grade of a Meaning → Word answer to card, saved as
// attemptID: graded against the meaning shown, the forms the card accepts and
// its example sentences.
func reverseAnswerGrade(userID int64, card ReverseCard, result GradeResult, attemptID int64) learning.AnswerGrade {
	contexts := make([]string, 0, len(card.Contexts))
	for _, c := range card.Contexts {
		contexts = append(contexts, c.Context)
	}
	return withGrading(learning.AnswerGrade{
		UserID: userID, QuizType: learning.AnswerQuizReverse, NotebookID: card.NotebookName,
		Expression: card.Expression, ReferenceMeaning: card.Meaning, AcceptedForms: card.AcceptedForms, Contexts: contexts,
		Attempt: learning.AttemptRef{LearningLogID: attemptID},
	}, result)
}

// rootFamilyAnswerGrade is the grade of the meaning typed for a Roots family,
// saved as the root_family_logs row attemptID. Its verdict is the meaning
// verdict, the one Mark as correct / incorrect flips.
func rootFamilyAnswerGrade(userID int64, r RootFamilyResult, attemptID int64) learning.AnswerGrade {
	return withGrading(learning.AnswerGrade{
		UserID: userID, QuizType: learning.AnswerQuizRootFamily, NotebookID: r.Family.Key.NotebookID,
		Expression: r.Family.Origin, OriginLanguage: r.Family.Language, OriginSense: r.Family.Key.Sense,
		ReferenceMeaning: r.Family.Meaning,
		Attempt:          learning.AttemptRef{RootFamilyLogID: attemptID},
	}, GradeResult{Correct: r.MeaningCorrect, Grading: r.meaningGrading})
}

// recordAnswerGrade writes g; see the comment at the top of this file.
func (s *Service) recordAnswerGrade(ctx context.Context, g learning.AnswerGrade) {
	if s.answerGrades == nil {
		return
	}
	if g.Attempt == (learning.AttemptRef{}) || g.GradedBy == "" {
		slog.ErrorContext(ctx, "answer grade not recorded: the attempt has no id or the answer no grader",
			"user_id", g.UserID, "quiz_type", g.QuizType, "notebook", g.NotebookID, "attempt", g.Attempt, "graded_by", g.GradedBy)
		return
	}
	if _, err := s.answerGrades.Create(ctx, g); err != nil {
		slog.ErrorContext(ctx, "answer grade not recorded",
			"user_id", g.UserID, "quiz_type", g.QuizType, "notebook", g.NotebookID, "attempt", g.Attempt, "error", err)
	}
}

// recordOverride records the learner's Mark as correct (correct) / incorrect
// on the grade of attempt.
func (s *Service) recordOverride(ctx context.Context, userID int64, attempt learning.AttemptRef, correct bool) {
	if s.answerGrades == nil {
		return
	}
	found, err := s.answerGrades.SetOverride(ctx, userID, attempt, correct, time.Now())
	s.logOverrideRecording(ctx, "override", userID, attempt, found, err)
}

// recordUndo restores the graded verdict on the grade of attempt.
func (s *Service) recordUndo(ctx context.Context, userID int64, attempt learning.AttemptRef) {
	if s.answerGrades == nil {
		return
	}
	found, err := s.answerGrades.ClearOverride(ctx, userID, attempt)
	s.logOverrideRecording(ctx, "undo", userID, attempt, found, err)
}

// logOverrideRecording logs a failed override / undo recording at Error
// level, and an attempt without a grade (saved before grades were recorded,
// or whose recording failed) at Warn level.
func (s *Service) logOverrideRecording(ctx context.Context, action string, userID int64, attempt learning.AttemptRef, found bool, err error) {
	if err != nil {
		slog.ErrorContext(ctx, "answer grade "+action+" not recorded", "user_id", userID, "attempt", attempt, "error", err)
		return
	}
	if !found {
		slog.WarnContext(ctx, "answer grade "+action+" not recorded: the attempt has no recorded grade", "user_id", userID, "attempt", attempt)
	}
}
