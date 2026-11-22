package quiz

import (
	"context"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// Mark as correct / Mark as incorrect on a Roots quiz result flips the
// MEANING verdict of one saved root family attempt — never the sort verdict.
// The attempt's overall verdict (sorted AND meaning), status, quality and
// interval are recomputed with the same rule as the original grade
// (rootFamilyInterval), so the next review follows the new verdict. Only the
// newest attempt of the family's series can be marked, and only that one row
// is rewritten. Relearn never calls this: it persists nothing.

// RootFamilyOverrideResult is a marked (or restored) attempt: its verdicts and
// next review, and the values it had before, which Undo restores.
type RootFamilyOverrideResult struct {
	SortedCorrectly bool
	MeaningCorrect  bool
	Correct         bool
	NextReviewDate  string
	Original        learning.RootFamilyLogValues
}

// OverrideRootFamilyMeaning marks the meaning of the user's attempt attemptID
// correct or incorrect.
func (s *Service) OverrideRootFamilyMeaning(ctx context.Context, userID, attemptID int64, markCorrect bool) (RootFamilyOverrideResult, error) {
	attempt, older, err := s.newestRootFamilyAttempt(ctx, userID, attemptID)
	if err != nil {
		return RootFamilyOverrideResult{}, err
	}
	calculator, err := s.rootFamilyCalculator(ctx, userID)
	if err != nil {
		return RootFamilyOverrideResult{}, err
	}
	correct := attempt.SortedCorrectly && markCorrect
	status, quality := notebook.LearnedStatusMisunderstood, int(notebook.QualityWrong)
	if correct {
		status, quality = notebook.LearnedStatusUnderstood, int(notebook.QualityCorrect)
	}
	values := learning.RootFamilyLogValues{
		MeaningCorrect: markCorrect,
		Status:         string(status),
		Quality:        quality,
		IntervalDays:   rootFamilyInterval(calculator, older, status, quality, attempt.LearnedAt),
	}
	result, err := s.rewriteRootFamilyAttempt(ctx, userID, attempt, values)
	if err != nil {
		return RootFamilyOverrideResult{}, err
	}
	s.recordOverride(ctx, userID, learning.AttemptRef{RootFamilyLogID: attemptID}, markCorrect)
	return result, nil
}

// UndoRootFamilyOverride restores the values an attempt had before it was
// marked (OverrideRootFamilyMeaning's Original).
func (s *Service) UndoRootFamilyOverride(ctx context.Context, userID, attemptID int64, original learning.RootFamilyLogValues) (RootFamilyOverrideResult, error) {
	status := notebook.LearnedStatus(original.Status)
	if (status != notebook.LearnedStatusUnderstood && status != notebook.LearnedStatusMisunderstood) ||
		original.Quality < 0 || original.Quality > int(notebook.QualityCorrectFast) || original.IntervalDays < 0 {
		return RootFamilyOverrideResult{}, apperr.Errorf(apperr.RootFamilyUndoInvalid, "undo of root family attempt %d carries invalid values %+v", attemptID, original)
	}
	attempt, _, err := s.newestRootFamilyAttempt(ctx, userID, attemptID)
	if err != nil {
		return RootFamilyOverrideResult{}, err
	}
	result, err := s.rewriteRootFamilyAttempt(ctx, userID, attempt, original)
	if err != nil {
		return RootFamilyOverrideResult{}, err
	}
	s.recordUndo(ctx, userID, learning.AttemptRef{RootFamilyLogID: attemptID})
	return result, nil
}

// newestRootFamilyAttempt loads the user's attempt and the older logs of its
// family's series (newest first). The attempt must exist, be the user's
// (RFQ-114) and be the newest of its series (RFQ-115).
func (s *Service) newestRootFamilyAttempt(ctx context.Context, userID, attemptID int64) (learning.RootFamilyLog, []notebook.LearningRecord, error) {
	if s.rootFamilyRepo == nil {
		return learning.RootFamilyLog{}, nil, apperr.Errorf(apperr.RootFamilyNoDatabase, "root family override needs a database")
	}
	attempt, ok, err := s.rootFamilyRepo.FindLog(ctx, userID, attemptID)
	if err != nil {
		return learning.RootFamilyLog{}, nil, apperr.Errorf(apperr.RootFamilyScheduleLoadFailed, "load root family attempt %d: %w", attemptID, err)
	}
	if !ok {
		return learning.RootFamilyLog{}, nil, apperr.Errorf(apperr.RootFamilyAttemptNotFound, "root family attempt %d is not a saved result of user %d", attemptID, userID)
	}
	logs, err := s.rootFamilyRepo.FindLogs(ctx, userID, []string{attempt.Key.NotebookID})
	if err != nil {
		return learning.RootFamilyLog{}, nil, apperr.Errorf(apperr.RootFamilyScheduleLoadFailed, "load the series of root family attempt %d: %w", attemptID, err)
	}
	canon := attempt.Key.Canonical()
	var series []learning.RootFamilyLog // newest first
	for _, l := range logs {
		if l.Key.Canonical() == canon {
			series = append(series, l)
		}
	}
	if len(series) == 0 || series[0].ID != attemptID {
		return learning.RootFamilyLog{}, nil, apperr.Errorf(apperr.RootFamilyAttemptNotLatest, "root family attempt %d of %q is not the newest of its series", attemptID, canon)
	}
	older := make([]notebook.LearningRecord, 0, len(series)-1)
	for _, l := range series[1:] {
		older = append(older, notebook.LearningRecord{
			Status: notebook.LearnedStatus(l.Status), LearnedAt: notebook.NewDate(l.LearnedAt),
			Quality: l.Quality, QuizType: string(notebook.QuizTypeRootFamily), IntervalDays: l.IntervalDays,
		})
	}
	return attempt, older, nil
}

// rewriteRootFamilyAttempt writes values onto the attempt's one row and
// reports the result, with the attempt's previous values as Original.
func (s *Service) rewriteRootFamilyAttempt(ctx context.Context, userID int64, attempt learning.RootFamilyLog, values learning.RootFamilyLogValues) (RootFamilyOverrideResult, error) {
	if err := s.rootFamilyRepo.UpdateLog(ctx, userID, attempt.ID, values); err != nil {
		if apperr.CodeOf(err) == apperr.Unknown {
			err = apperr.Errorf(apperr.RootFamilyOverrideFailed, "rewrite root family attempt %d: %w", attempt.ID, err)
		}
		return RootFamilyOverrideResult{}, err
	}
	saved := savedAttempt(&learning.LearningLog{LearnedAt: attempt.LearnedAt, IntervalDays: values.IntervalDays})
	return RootFamilyOverrideResult{
		SortedCorrectly: attempt.SortedCorrectly,
		MeaningCorrect:  values.MeaningCorrect,
		Correct:         attempt.SortedCorrectly && values.MeaningCorrect,
		NextReviewDate:  saved.NextReviewDate,
		Original: learning.RootFamilyLogValues{
			MeaningCorrect: attempt.MeaningCorrect, Status: attempt.Status, Quality: attempt.Quality, IntervalDays: attempt.IntervalDays,
		},
	}, nil
}
