package learning

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/schemas"
)

// TestDBLearningRepository_Attempts_LivePostgres_Integration pins the
// AttemptStore queries against a real Postgres: Create returns the row id, the
// series of an attempt is the user's logs of the same note in the same log
// slot newest first, and an attempt is only found and rewritten for its owner.
func TestDBLearningRepository_Attempts_LivePostgres_Integration(t *testing.T) {
	dsn := os.Getenv("LANGNER_INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("LANGNER_INTEGRATION_DB_URL not set")
	}
	db, err := sqlx.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Ping())
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))

	ctx := context.Background()
	repo := NewDBLearningRepository(db)
	newUser := func(name string) int64 {
		var id int64
		require.NoError(t, db.Get(&id, `INSERT INTO users (google_sub, username) VALUES ($1, $1) RETURNING id`, name))
		return id
	}
	owner, other := newUser("attempt-owner"), newUser("attempt-other")
	base := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	create := func(userID int64, quizType, status string, quality, interval, day int) LearningLog {
		l := &LearningLog{
			UserID: userID, Expression: "break the ice", Status: status, LearnedAt: base.AddDate(0, 0, day),
			Quality: quality, QuizType: quizType, IntervalDays: interval, SourceNotebookID: "idioms",
		}
		require.NoError(t, repo.Create(ctx, l))
		require.NotZero(t, l.ID, "Create returns the new row's id")
		return *l
	}
	first := create(owner, "notebook", "understood", 4, 7, 0)
	free := create(owner, "freeform", "usable", 4, 30, 8)
	create(owner, "reverse", "misunderstood", 1, 1, 9)
	create(other, "notebook", "misunderstood", 1, 1, 40)
	latest := create(owner, "notebook", "misunderstood", 1, 7, 39)

	t.Run("the series is the owner's logs of the slot, newest first", func(t *testing.T) {
		attempt, series, err := repo.FindAttemptSeries(ctx, owner, latest.ID)
		require.NoError(t, err)
		assert.Equal(t, latest.ID, attempt.ID)
		var ids []int64
		for _, l := range series {
			ids = append(ids, l.ID)
		}
		assert.Equal(t, []int64{latest.ID, free.ID, first.ID}, ids)
	})

	t.Run("update rewrites the row and returns its originals", func(t *testing.T) {
		res, err := repo.UpdateAttempt(ctx, owner, latest.ID, UpdateLogValues{Status: "understood", Quality: 4, IntervalDays: 90})
		require.NoError(t, err)
		assert.Equal(t, UpdateLogResult{
			OriginalQuality: 1, OriginalStatus: "misunderstood", OriginalIntervalDays: 7,
			NewQuality: 4, NewStatus: "understood", NewIntervalDays: 90,
			NewNextReviewDate: base.AddDate(0, 0, 39+90).Format("2006-01-02"),
		}, res)
		var got LearningLog
		require.NoError(t, db.Get(&got, `SELECT id, status, quality, interval_days FROM learning_logs WHERE id = $1`, latest.ID))
		assert.Equal(t, "understood", got.Status)
		assert.Equal(t, 4, got.Quality)
		assert.Equal(t, 90, got.IntervalDays)
	})

	t.Run("another user's attempt is not found and not changed", func(t *testing.T) {
		var before LearningLog
		require.NoError(t, db.Get(&before, `SELECT id, status, quality, interval_days FROM learning_logs WHERE id = $1`, latest.ID))

		_, _, err := repo.FindAttemptSeries(ctx, other, latest.ID)
		require.ErrorIs(t, err, ErrLogNotFound)
		assert.Equal(t, apperr.OverrideAttemptNotFound, apperr.CodeOf(err))
		_, err = repo.UpdateAttempt(ctx, other, latest.ID, UpdateLogValues{Status: "misunderstood", Quality: 1, IntervalDays: 1})
		require.ErrorIs(t, err, ErrLogNotFound)
		assert.Equal(t, apperr.OverrideAttemptNotFound, apperr.CodeOf(err))

		var after LearningLog
		require.NoError(t, db.Get(&after, `SELECT id, status, quality, interval_days FROM learning_logs WHERE id = $1`, latest.ID))
		assert.Equal(t, before, after)
	})

	t.Run("an attempt that doesn't exist is not found", func(t *testing.T) {
		_, _, err := repo.FindAttemptSeries(ctx, owner, latest.ID+1000)
		require.ErrorIs(t, err, ErrLogNotFound)
		_, err = repo.UpdateAttempt(ctx, owner, latest.ID+1000, UpdateLogValues{Status: "understood", Quality: 4, IntervalDays: 7})
		require.ErrorIs(t, err, ErrLogNotFound)
	})
}
