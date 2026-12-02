package learning

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
)

func TestDBLearningRepository_FindAll(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		setupMock func(mock sqlmock.Sqlmock)
		wantLen   int
		wantErr   bool
	}{
		{
			name: "returns all learning logs",
			setupMock: func(mock sqlmock.Sqlmock) {
				rows := sqlmock.NewRows([]string{
					"id", "note_id", "status", "learned_at", "quality", "response_time_ms", "quiz_type", "interval_days", "source_notebook_id", "created_at", "updated_at",
				}).
					AddRow(1, 10, "understood", now, 4, 1500, "notebook", 7, "", now, now).
					AddRow(2, 11, "misunderstood", now, 1, 3000, "freeform", 1, "", now, now)
				mock.ExpectQuery("SELECT id, COALESCE\\(user_id, 0\\) AS user_id").WillReturnRows(rows)
			},
			wantLen: 2,
		},
		{
			name: "db error",
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery("SELECT id, COALESCE\\(user_id, 0\\) AS user_id").
					WillReturnError(fmt.Errorf("connection refused"))
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()

			sqlxDB := sqlx.NewDb(db, "pgx")
			repo := NewDBLearningRepository(sqlxDB)
			tt.setupMock(mock)

			got, err := repo.FindAll(context.Background())
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, got, tt.wantLen)

			assert.Equal(t, int64(10), got[0].NoteID)
			assert.Equal(t, "understood", got[0].Status)
			assert.Equal(t, int64(11), got[1].NoteID)
			assert.Equal(t, "misunderstood", got[1].Status)

			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDBLearningRepository_Create(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		log       *LearningLog
		setupMock func(mock sqlmock.Sqlmock)
		wantErr   bool
	}{
		{
			name: "inserts a single learning log",
			log:  &LearningLog{UserID: 5, NoteID: 10, Status: "understood", LearnedAt: now, Quality: 4, ResponseTimeMs: 1500, QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "nb-1"},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery("INSERT INTO learning_logs").
					WithArgs(int64(5), int64(10), int64(0), int64(0), "understood", now, 4, 1500, "notebook", 7, "nb-1", "").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
			},
		},
		{
			name: "db error propagates",
			log:  &LearningLog{UserID: 5, NoteID: 10, Status: "understood", LearnedAt: now, Quality: 4, ResponseTimeMs: 1500, QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "nb-1"},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery("INSERT INTO learning_logs").
					WillReturnError(fmt.Errorf("connection refused"))
			},
			wantErr: true,
		},
		{
			// Quiz-answer path: NoteID is 0 and Expression is set, so
			// ensureNoteExists gets called. When the note doesn't
			// exist yet, the UPSERT inserts it and RETURNING gives us
			// the new id (61); the log then lands with that id.
			name: "quiz answer without NoteID upserts note then writes log",
			log: &LearningLog{
				UserID:     5,
				Expression: "serendipity", OriginalExpression: "",
				Status: "understood", LearnedAt: now, Quality: 4, ResponseTimeMs: 1500,
				QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "nb-1",
			},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(`INSERT INTO notes \("usage", entry, meaning\) VALUES \(\$1, \$2, \$3\)\s+ON CONFLICT \("usage", entry\) WHERE sense_id = '' DO UPDATE SET "usage" = EXCLUDED\."usage"\s+RETURNING id`).
					WithArgs("serendipity", "serendipity", "").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(61)))
				mock.ExpectQuery("INSERT INTO learning_logs").
					WithArgs(int64(5), int64(61), int64(0), int64(0), "understood", now, 4, 1500, "notebook", 7, "nb-1", "").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
			},
		},
		{
			// The bug the user hit: the note already exists in the DB
			// (imported via sync-db), so the previous SELECT-then-
			// INSERT path would see SELECT return ErrNoRows (or race
			// with another writer) and then hit the (usage, entry)
			// unique constraint on the follow-up INSERT. The new
			// ON CONFLICT DO UPDATE ... RETURNING atomically hands
			// back the existing row's id — regression lock so a
			// refactor can't reintroduce the race.
			name: "quiz answer when note already exists returns existing id via ON CONFLICT",
			log: &LearningLog{
				UserID:     5,
				Expression: "cardiology", OriginalExpression: "",
				Status: "misunderstood", LearnedAt: now, Quality: 1, ResponseTimeMs: 3000,
				QuizType: "notebook", IntervalDays: 1, SourceNotebookID: "wpme",
			},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(`INSERT INTO notes .* ON CONFLICT \("usage", entry\) WHERE sense_id = '' DO UPDATE .* RETURNING id`).
					WithArgs("cardiology", "cardiology", "").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))
				mock.ExpectQuery("INSERT INTO learning_logs").
					WithArgs(int64(5), int64(42), int64(0), int64(0), "misunderstood", now, 1, 3000, "notebook", 1, "wpme", "").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()

			sqlxDB := sqlx.NewDb(db, "pgx")
			repo := NewDBLearningRepository(sqlxDB)
			tt.setupMock(mock)

			err = repo.Create(context.Background(), tt.log)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, int64(77), tt.log.ID, "the inserted row's id comes back on the log")

			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDBLearningRepository_BatchCreate(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		logs      []*LearningLog
		setupMock func(mock sqlmock.Sqlmock)
		wantErr   bool
	}{
		{
			name: "creates multiple logs with multi-row insert",
			logs: []*LearningLog{
				{UserID: 5, NoteID: 10, Status: "understood", LearnedAt: now, Quality: 4, ResponseTimeMs: 1500, QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "nb-1"},
				{UserID: 5, NoteID: 11, Status: "misunderstood", LearnedAt: now, Quality: 1, ResponseTimeMs: 3000, QuizType: "freeform", IntervalDays: 1, SourceNotebookID: "nb-2"},
			},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectBegin()
				mock.ExpectExec("INSERT INTO learning_logs \\(user_id, note_id, origin_id, correction_id, status, learned_at, quality, response_time_ms, quiz_type, interval_days, source_notebook_id, concept_key\\) VALUES \\(\\$1, \\$2, \\$3, \\$4, \\$5, \\$6, \\$7, \\$8, \\$9, \\$10, \\$11, \\$12\\), \\(\\$13, \\$14, \\$15, \\$16, \\$17, \\$18, \\$19, \\$20, \\$21, \\$22, \\$23, \\$24\\)").
					WithArgs(
						int64(5), int64(10), nil, nil, "understood", now, 4, 1500, "notebook", 7, "nb-1", "",
						int64(5), int64(11), nil, nil, "misunderstood", now, 1, 3000, "freeform", 1, "nb-2", "",
					).
					WillReturnResult(sqlmock.NewResult(1, 2))
				mock.ExpectCommit()
			},
		},
		{
			name: "empty slice returns nil",
			logs: []*LearningLog{},
			setupMock: func(mock sqlmock.Sqlmock) {
				// No expectations
			},
		},
		{
			name: "db error propagates",
			logs: []*LearningLog{
				{UserID: 5, NoteID: 10, Status: "understood", LearnedAt: now, Quality: 4, ResponseTimeMs: 1500, QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "nb-1"},
			},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectBegin()
				mock.ExpectExec("INSERT INTO learning_logs").
					WillReturnError(fmt.Errorf("duplicate entry"))
				mock.ExpectRollback()
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()

			sqlxDB := sqlx.NewDb(db, "pgx")
			repo := NewDBLearningRepository(sqlxDB)
			tt.setupMock(mock)

			err = repo.BatchCreate(context.Background(), tt.logs)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)

			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// TestDBLearningRepository_UpdateLog_Values locks in the DB-side shape
// of OverrideAnswer / UndoOverrideAnswer: SELECT the matching row by
// (note_id, quiz_type, learned_at), UPDATE it with exactly the values the
// caller computed (no interval guessed here), and hand back the
// pre-update values for the frontend Undo flow.
func TestDBLearningRepository_UpdateLog_Values(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	sqlxDB := sqlx.NewDb(db, "pgx")
	repo := NewDBLearningRepository(sqlxDB)

	learnedAt := time.Date(2026, 6, 29, 10, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT id, status, quality, interval_days, learned_at FROM learning_logs`).
		WithArgs(int64(42), "notebook", "2026-06-29", int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "quality", "interval_days", "learned_at"}).
			AddRow(int64(7), "misunderstood", 1, 1, learnedAt))
	mock.ExpectExec(`UPDATE learning_logs SET status = \$1, quality = \$2, interval_days = \$3 WHERE id = \$4`).
		WithArgs("understood", 4, 3, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	res, err := repo.UpdateLog(context.Background(), UpdateLogInput{
		NoteID:    42,
		QuizType:  "notebook",
		LearnedAt: learnedAt,
		Values: &UpdateLogValues{
			Status:       "understood",
			Quality:      4,
			IntervalDays: 3,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "misunderstood", res.OriginalStatus, "OriginalStatus surfaces the pre-override value for Undo")
	assert.Equal(t, 1, res.OriginalQuality)
	assert.Equal(t, 1, res.OriginalIntervalDays)
	assert.Equal(t, "understood", res.NewStatus)
	assert.Equal(t, 4, res.NewQuality)
	assert.Equal(t, 3, res.NewIntervalDays, "the caller's interval is written verbatim")
	assert.Equal(t, "2026-07-02", res.NewNextReviewDate, "next review = learned_at + the written interval")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestDBLearningRepository_UpdateLog_NotFound pins that UpdateLog never
// reports success when it wrote nothing: a missing note or a missing attempt
// is ErrLogNotFound, incomplete input is an error, and a real DB failure is
// returned as-is (not disguised as not-found). Each case runs no UPDATE.
func TestDBLearningRepository_UpdateLog_NotFound(t *testing.T) {
	learnedAt := time.Date(2026, 6, 29, 0, 0, 0, 0, time.UTC)
	values := &UpdateLogValues{Status: "understood", Quality: 4, IntervalDays: 7}
	tests := []struct {
		name      string
		in        UpdateLogInput
		setupMock func(mock sqlmock.Sqlmock)
		wantCode  apperr.Code // set when the lookup missed: ErrLogNotFound with this code
	}{
		{
			name: "no attempt on that date",
			in:   UpdateLogInput{NoteID: 42, QuizType: "notebook", LearnedAt: learnedAt, Values: values},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(`SELECT id, status, quality, interval_days, learned_at FROM learning_logs`).
					WithArgs(int64(42), "notebook", "2026-06-29", int64(0)).
					WillReturnError(sql.ErrNoRows)
			},
			wantCode: apperr.OverrideDBNoAttemptOnDate,
		},
		{
			name: "no note with the sense id",
			in:   UpdateLogInput{ID: "sense-1", QuizType: "notebook", LearnedAt: learnedAt, Values: values},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(`SELECT id FROM notes WHERE sense_id = \$1`).
					WithArgs("sense-1").
					WillReturnError(sql.ErrNoRows)
			},
			wantCode: apperr.OverrideDBNoNoteForSenseID,
		},
		{
			name: "no note with the expression",
			in:   UpdateLogInput{Expression: "break the ice", QuizType: "notebook", LearnedAt: learnedAt, Values: values},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(`SELECT id FROM notes WHERE "usage" = \$1 AND entry = \$2`).
					WithArgs("break the ice", "break the ice").
					WillReturnError(sql.ErrNoRows)
			},
			wantCode: apperr.OverrideDBNoNoteForExpression,
		},
		{
			name: "query failure is returned, not reported as not found",
			in:   UpdateLogInput{NoteID: 42, QuizType: "notebook", LearnedAt: learnedAt, Values: values},
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(`SELECT id, status, quality, interval_days, learned_at FROM learning_logs`).
					WillReturnError(fmt.Errorf("connection reset"))
			},
		},
		{
			name:      "no values",
			in:        UpdateLogInput{NoteID: 42, QuizType: "notebook", LearnedAt: learnedAt},
			setupMock: func(sqlmock.Sqlmock) {},
		},
		{
			name:      "no learned_at",
			in:        UpdateLogInput{NoteID: 42, QuizType: "notebook", Values: values},
			setupMock: func(sqlmock.Sqlmock) {},
		},
		{
			name:      "no key to find the note by",
			in:        UpdateLogInput{QuizType: "notebook", LearnedAt: learnedAt, Values: values},
			setupMock: func(sqlmock.Sqlmock) {},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			repo := NewDBLearningRepository(sqlx.NewDb(db, "pgx"))
			tt.setupMock(mock)

			_, err = repo.UpdateLog(context.Background(), tt.in)
			require.Error(t, err, "nothing was written, so UpdateLog must not report success")
			assert.Equal(t, tt.wantCode != "", errors.Is(err, ErrLogNotFound))
			if tt.wantCode != "" {
				assert.Equal(t, tt.wantCode, apperr.CodeOf(err))
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
