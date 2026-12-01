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

// TestDBLearningRepository_Create_LivePostgres_Integration exercises
// the quiz-answer write path against a real Postgres — the exact
// scenario the sqlmock tests can't verify because sqlmock accepts any
// query pattern regardless of the DB's actual constraint semantics.
//
// The test reproduces the bug the user hit in production: answer a
// quiz for an expression whose note already exists in the DB (which
// is what happens once sync-db has imported the source data). Under
// the old SELECT-then-INSERT ensureNoteExists, the second call would
// hit the (usage, entry) unique constraint. Under the new UPSERT it
// returns the existing note's id without an error.
//
// Requires LANGNER_INTEGRATION_DB_URL pointing at a writable
// throwaway Postgres. Skipped otherwise so local test runs stay
// fast. CI wires this to the postgres:16 service container that
// validate-examples already spins up.
func TestDBLearningRepository_Create_LivePostgres_Integration(t *testing.T) {
	dsn := os.Getenv("LANGNER_INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("LANGNER_INTEGRATION_DB_URL not set")
	}

	db, err := sqlx.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Ping())

	// Fresh schema so the test doesn't depend on ordering with other
	// tests or leftover state.
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))

	repo := NewDBLearningRepository(db)
	baseTime := time.Date(2026, 7, 4, 12, 0, 0, 0, time.UTC)

	// A runtime learning-log write must be attributed to a user (auth Phase 2),
	// so seed an account and stamp every log below with its id.
	var userID int64
	require.NoError(t, db.Get(&userID,
		`INSERT INTO users (google_sub, username) VALUES ('repo-int-user', 'repo-int-user') RETURNING id`))

	// First quiz answer for "cardiology" — note doesn't exist yet.
	logA := &LearningLog{
		UserID:     userID,
		Expression: "cardiology", OriginalExpression: "",
		Status: "understood", LearnedAt: baseTime, Quality: 4, ResponseTimeMs: 1500,
		QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "wpme",
	}
	require.NoError(t, repo.Create(context.Background(), logA))

	var noteCount int
	require.NoError(t, db.Get(&noteCount, `SELECT COUNT(*) FROM notes WHERE "usage" = 'cardiology' AND entry = 'cardiology'`))
	assert.Equal(t, 1, noteCount, "first answer must create exactly one note row")

	// Second quiz answer for the same expression — note NOW exists.
	// This is the code path the user's error was on. Old behavior:
	// SELECT-then-INSERT raced or missed and violated the unique
	// constraint. New behavior: UPSERT returns the existing id and
	// the log lands cleanly.
	logB := &LearningLog{
		UserID:     userID,
		Expression: "cardiology", OriginalExpression: "",
		Status: "misunderstood", LearnedAt: baseTime.Add(1 * time.Hour), Quality: 1, ResponseTimeMs: 3000,
		QuizType: "notebook", IntervalDays: 1, SourceNotebookID: "wpme",
	}
	require.NoError(t, repo.Create(context.Background(), logB),
		"second answer for existing note must NOT violate the (usage, entry) unique constraint")

	require.NoError(t, db.Get(&noteCount, `SELECT COUNT(*) FROM notes WHERE "usage" = 'cardiology' AND entry = 'cardiology'`))
	assert.Equal(t, 1, noteCount, "second answer must reuse the existing note, not create a second row")

	// Both logs must be linked to the same note.
	var logCount int
	require.NoError(t, db.Get(&logCount, `
		SELECT COUNT(*) FROM learning_logs ll
		JOIN notes n ON n.id = ll.note_id
		WHERE n."usage" = 'cardiology' AND n.entry = 'cardiology'`))
	assert.Equal(t, 2, logCount, "both quiz answers must be persisted against the shared note")

	// Different Expression + non-empty OriginalExpression — the
	// definitions-book variant where card.Entry is the Definition
	// and card.OriginalEntry is the Expression. ensureNoteExists
	// uses (Expression, OriginalExpression) as (usage, entry), and
	// must handle that shape without error too.
	logC := &LearningLog{
		UserID:     userID,
		Expression: "cardiologist", OriginalExpression: "cardiologists",
		Status: "understood", LearnedAt: baseTime.Add(2 * time.Hour), Quality: 4, ResponseTimeMs: 1200,
		QuizType: "notebook", IntervalDays: 3, SourceNotebookID: "wpme",
	}
	require.NoError(t, repo.Create(context.Background(), logC),
		"definitions-book card (Expression != OriginalExpression) must also upsert cleanly")

	require.NoError(t, db.Get(&noteCount, `SELECT COUNT(*) FROM notes WHERE "usage" = 'cardiologist' AND entry = 'cardiologists'`))
	assert.Equal(t, 1, noteCount, "definitions-book card creates its own note row keyed by (Expression, OriginalExpression)")
}

// TestFindSummaryByTargets_ForwardLegacyInterval_Integration pins that the
// quiz-options summary keeps a word's whole forward series when any of its
// forward logs has no stored interval. Standard ("notebook") and freeform
// answers share one forward series (LearnedLogs), and the legacy fallback for
// an interval-less log counts the correct answers across that whole series.
// Deciding "has a legacy interval" per quiz type instead dropped the older
// Standard answers when only a freeform log lacked an interval, so the start
// screen counted the word as due while the quiz itself did not.
func TestFindSummaryByTargets_ForwardLegacyInterval_Integration(t *testing.T) {
	dsn := os.Getenv("LANGNER_INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("LANGNER_INTEGRATION_DB_URL not set")
	}
	db, err := sqlx.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))
	ctx := context.Background()

	var userID, noteID int64
	require.NoError(t, db.Get(&userID, `INSERT INTO users (google_sub, username) VALUES ('summary-sub', 'summary') RETURNING id`))
	require.NoError(t, db.Get(&noteID, `INSERT INTO notes ("usage", entry, meaning) VALUES ('concise', 'concise', 'brief') RETURNING id`))
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	logs := []*LearningLog{
		{UserID: userID, NoteID: noteID, Status: "understood", LearnedAt: base, Quality: 4, QuizType: "notebook", IntervalDays: 7},
		{UserID: userID, NoteID: noteID, Status: "understood", LearnedAt: base.AddDate(0, 0, 10), Quality: 4, QuizType: "notebook", IntervalDays: 30},
		{UserID: userID, NoteID: noteID, Status: "usable", LearnedAt: base.AddDate(0, 0, 40), Quality: 5, QuizType: "notebook", IntervalDays: 90},
		{UserID: userID, NoteID: noteID, Status: "", LearnedAt: base.AddDate(0, 0, 50), Quality: 1, QuizType: "freeform", IntervalDays: 0},
		{UserID: userID, NoteID: noteID, Status: "misunderstood", LearnedAt: base.AddDate(0, 0, 5), Quality: 1, QuizType: "reverse", IntervalDays: 1},
		{UserID: userID, NoteID: noteID, Status: "understood", LearnedAt: base.AddDate(0, 0, 8), Quality: 4, QuizType: "reverse", IntervalDays: 3},
	}
	repo := NewDBLearningRepository(db)
	require.NoError(t, repo.BatchCreate(ctx, logs))

	got, err := repo.FindSummaryByTargets(ctx, []int64{noteID}, nil, nil, userID)
	require.NoError(t, err)
	count := map[string]int{}
	for _, l := range got {
		count[l.QuizType]++
	}
	assert.Equal(t, map[string]int{"notebook": 3, "freeform": 1, "reverse": 1}, count,
		"every forward log is kept because a freeform log has no interval; the reverse series keeps only its newest (correct) log")
}
