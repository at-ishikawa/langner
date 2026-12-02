package learning

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// AttemptStore reads and rewrites one learning log by its row id — the
// attempt id the quiz returns when it saves an answer. Mark as correct /
// incorrect and Undo use it so they rewrite exactly the attempt the result
// card shows, without matching it by word or date. Only the database has row
// ids; the YAML learning history doesn't implement it.
type AttemptStore interface {
	// FindAttemptSeries returns the user's attempt attemptID and its series,
	// newest first by (learned_at, id): the user's logs of the same note /
	// origin / grammar correction in the same log slot (notebook.LogSlot),
	// the attempt included. An attempt that doesn't exist or isn't the user's
	// returns ErrLogNotFound with code OVR-109.
	FindAttemptSeries(ctx context.Context, userID, attemptID int64) (attempt LearningLog, series []LearningLog, err error)
	// UpdateAttempt writes values onto the user's attempt attemptID and returns
	// its values from before the update. An attempt that doesn't exist or
	// isn't the user's returns ErrLogNotFound with code OVR-109.
	UpdateAttempt(ctx context.Context, userID, attemptID int64, values UpdateLogValues) (UpdateLogResult, error)
}

var _ AttemptStore = (*DBLearningRepository)(nil)

// attemptNotFound is the error for an attempt id that is not one of the
// user's learning logs.
func attemptNotFound(userID, attemptID int64) error {
	return NotFound(apperr.OverrideAttemptNotFound, "user %d has no learning log %d", userID, attemptID)
}

// FindAttemptSeries implements AttemptStore.
func (r *DBLearningRepository) FindAttemptSeries(ctx context.Context, userID, attemptID int64) (LearningLog, []LearningLog, error) {
	var attempt LearningLog
	err := r.db.GetContext(ctx, &attempt, selectScopedLearningLogColumns+` WHERE id = $1 AND user_id = $2`, attemptID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return LearningLog{}, nil, attemptNotFound(userID, attemptID)
	}
	if err != nil {
		return LearningLog{}, nil, fmt.Errorf("find learning log %d: %w", attemptID, err)
	}

	targetColumn, targetID := "note_id", attempt.NoteID
	switch {
	case attempt.OriginID != 0:
		targetColumn, targetID = "origin_id", attempt.OriginID
	case attempt.CorrectionID != 0:
		targetColumn, targetID = "correction_id", attempt.CorrectionID
	}
	var logs []LearningLog
	if err := r.db.SelectContext(ctx, &logs, selectScopedLearningLogColumns+` WHERE `+targetColumn+` = $1 AND user_id = $2
		ORDER BY learned_at DESC, id DESC`, targetID, userID); err != nil {
		return LearningLog{}, nil, fmt.Errorf("load the series of learning log %d: %w", attemptID, err)
	}
	slot := notebook.LogSlot(notebook.QuizType(attempt.QuizType))
	series := make([]LearningLog, 0, len(logs))
	for _, l := range logs {
		if notebook.LogSlot(notebook.QuizType(l.QuizType)) == slot {
			series = append(series, l)
		}
	}
	return attempt, series, nil
}

// UpdateAttempt implements AttemptStore. It reads the original values and
// writes the new ones in one statement.
func (r *DBLearningRepository) UpdateAttempt(ctx context.Context, userID, attemptID int64, values UpdateLogValues) (UpdateLogResult, error) {
	var row struct {
		Status       string    `db:"status"`
		Quality      int       `db:"quality"`
		IntervalDays int       `db:"interval_days"`
		LearnedAt    time.Time `db:"learned_at"`
	}
	err := r.db.GetContext(ctx, &row, `
		UPDATE learning_logs l SET status = $1, quality = $2, interval_days = $3
		FROM (SELECT id, status, quality, interval_days FROM learning_logs WHERE id = $4 AND user_id = $5 FOR UPDATE) old
		WHERE l.id = old.id
		RETURNING old.status, old.quality, old.interval_days, l.learned_at`,
		values.Status, values.Quality, values.IntervalDays, attemptID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return UpdateLogResult{}, attemptNotFound(userID, attemptID)
	}
	if err != nil {
		return UpdateLogResult{}, fmt.Errorf("update learning log %d: %w", attemptID, err)
	}
	return UpdateLogResult{
		OriginalQuality:      row.Quality,
		OriginalStatus:       row.Status,
		OriginalIntervalDays: row.IntervalDays,
		NewQuality:           values.Quality,
		NewStatus:            values.Status,
		NewIntervalDays:      values.IntervalDays,
		NewNextReviewDate:    row.LearnedAt.AddDate(0, 0, values.IntervalDays).Format("2006-01-02"),
	}, nil
}
