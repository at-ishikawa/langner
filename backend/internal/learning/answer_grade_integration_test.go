package learning

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/schemas"
)

// TestDBAnswerGradeRepository_LivePostgres_Integration covers the answer_grades
// store: create, override and undo by attempt, and the export pages (since,
// overridden only, page order, another user's rows never returned).
func TestDBAnswerGradeRepository_LivePostgres_Integration(t *testing.T) {
	dsn := os.Getenv("LANGNER_INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("LANGNER_INTEGRATION_DB_URL not set")
	}
	db, err := sqlx.Open("pgx", database.WithServerQueryMode(dsn))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))
	ctx := context.Background()

	seedUser := func(name string) int64 {
		var id int64
		require.NoError(t, db.Get(&id, `INSERT INTO users (google_sub, username) VALUES ($1, $1) RETURNING id`, name))
		return id
	}
	learner, other := seedUser("grades-learner"), seedUser("grades-other")
	var noteID int64
	require.NoError(t, db.Get(&noteID, `INSERT INTO notes (usage, entry, meaning, level, dictionary_number) VALUES ('break the ice', 'break the ice', 'to make people feel relaxed', '', 0) RETURNING id`))
	logID := func(user int64, at time.Time) int64 {
		var id int64
		require.NoError(t, db.Get(&id, `INSERT INTO learning_logs (note_id, status, learned_at, quality, quiz_type, interval_days, user_id)
			VALUES ($1, 'misunderstood', $2, 1, 'notebook', 1, $3) RETURNING id`, noteID, at, user))
		return id
	}

	repo := NewDBAnswerGradeRepository(db)
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var ids []int64
	for i := range 5 {
		attempt := logID(learner, base.Add(time.Duration(i)*time.Hour))
		id, err := repo.Create(ctx, AnswerGrade{
			UserID: learner, QuizType: AnswerQuizStandard, NotebookID: "idioms", Expression: "break the ice",
			ReferenceMeaning: "to make people feel relaxed", Contexts: []string{"She told a joke to break the ice."},
			Answer: "to ease tension", GradedBy: GradedByModel, GraderReason: "too vague",
			Provider: "openai", Model: "gpt-4o-mini", PromptVersion: "v1",
			Attempt: AttemptRef{LearningLogID: attempt},
		})
		require.NoError(t, err)
		ids = append(ids, id)
		_, err = db.Exec(`UPDATE answer_grades SET created_at = $1 WHERE id = $2`, base.Add(time.Duration(i)*time.Hour), id)
		require.NoError(t, err)
	}
	otherAttempt := logID(other, base)
	_, err = repo.Create(ctx, AnswerGrade{
		UserID: other, QuizType: AnswerQuizReverse, NotebookID: "idioms", Expression: "break the ice",
		ReferenceMeaning: "to make people feel relaxed", Answer: "break the ice", GradedBy: GradedByMatcher,
		GraderCorrect: true, GradedCorrect: true, Attempt: AttemptRef{LearningLogID: otherAttempt},
	})
	require.NoError(t, err)

	page := func(t *testing.T, q AnswerGradeQuery) []AnswerGrade {
		t.Helper()
		got, err := repo.FindPage(ctx, q)
		require.NoError(t, err)
		return got
	}
	gradeIDs := func(gs []AnswerGrade) []int64 {
		out := make([]int64, len(gs))
		for i, g := range gs {
			out[i] = g.ID
		}
		return out
	}

	t.Run("create stores every field", func(t *testing.T) {
		got := page(t, AnswerGradeQuery{UserID: learner, Limit: 1})
		require.Len(t, got, 1)
		g := got[0]
		assert.Equal(t, ids[0], g.ID)
		assert.Equal(t, []string{"She told a joke to break the ice."}, g.Contexts)
		assert.Nil(t, g.AcceptedForms)
		assert.Equal(t, "to ease tension", g.Answer)
		assert.Equal(t, GradedByModel, g.GradedBy)
		assert.Equal(t, "v1", g.PromptVersion)
		assert.False(t, g.FinalCorrect)
		assert.Nil(t, g.OverriddenAt)
		assert.Positive(t, g.Attempt.LearningLogID)
	})

	t.Run("pages in order, never another user's rows", func(t *testing.T) {
		first := page(t, AnswerGradeQuery{UserID: learner, Limit: 2})
		require.Len(t, first, 2)
		last := first[1]
		second := page(t, AnswerGradeQuery{UserID: learner, Limit: 2, After: AnswerGradeCursor{CreatedAt: last.CreatedAt, ID: last.ID}})
		third := page(t, AnswerGradeQuery{UserID: learner, Limit: 2, After: AnswerGradeCursor{CreatedAt: second[1].CreatedAt, ID: second[1].ID}})
		all := append(append(gradeIDs(first), gradeIDs(second)...), gradeIDs(third)...)
		assert.Equal(t, ids, all)
	})

	t.Run("since", func(t *testing.T) {
		assert.Equal(t, ids[3:], gradeIDs(page(t, AnswerGradeQuery{UserID: learner, Since: base.Add(3 * time.Hour), Limit: 10})))
	})

	t.Run("override, undo and overridden only", func(t *testing.T) {
		first := page(t, AnswerGradeQuery{UserID: learner, Limit: 10})
		attempt := first[2].Attempt
		at := base.Add(24 * time.Hour)

		found, err := repo.SetOverride(ctx, other, attempt, true, at)
		require.NoError(t, err)
		assert.False(t, found, "another user's attempt is not found")

		found, err = repo.SetOverride(ctx, learner, attempt, true, at)
		require.NoError(t, err)
		assert.True(t, found)
		overridden := page(t, AnswerGradeQuery{UserID: learner, OverriddenOnly: true, Limit: 10})
		require.Len(t, overridden, 1)
		assert.Equal(t, ids[2], overridden[0].ID)
		assert.True(t, overridden[0].FinalCorrect)
		assert.False(t, overridden[0].GradedCorrect)
		require.NotNil(t, overridden[0].OverriddenAt)
		assert.True(t, at.Equal(*overridden[0].OverriddenAt))

		found, err = repo.ClearOverride(ctx, learner, attempt)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Empty(t, page(t, AnswerGradeQuery{UserID: learner, OverriddenOnly: true, Limit: 10}))
		assert.False(t, page(t, AnswerGradeQuery{UserID: learner, Limit: 10})[2].FinalCorrect)

		found, err = repo.SetOverride(ctx, learner, AttemptRef{LearningLogID: 999999}, true, at)
		require.NoError(t, err)
		assert.False(t, found, "an attempt with no grade")
		_, err = repo.ClearOverride(ctx, learner, AttemptRef{})
		assert.ErrorContains(t, err, "names no log")
	})

	t.Run("page size is bounded", func(t *testing.T) {
		for _, limit := range []int{0, MaxAnswerGradePage + 1} {
			_, err := repo.FindPage(ctx, AnswerGradeQuery{UserID: learner, Limit: limit})
			assert.ErrorContains(t, err, "page size")
		}
	})

	t.Run("deleting the attempt keeps its grade", func(t *testing.T) {
		before := page(t, AnswerGradeQuery{UserID: learner, Limit: 10})
		_, err := db.Exec(`DELETE FROM learning_logs WHERE id = $1`, before[4].Attempt.LearningLogID)
		require.NoError(t, err)
		after := page(t, AnswerGradeQuery{UserID: learner, Limit: 10})
		require.Len(t, after, 5)
		assert.Zero(t, after[4].Attempt.LearningLogID)
	})
}
