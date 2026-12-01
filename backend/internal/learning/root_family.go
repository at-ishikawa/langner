package learning

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/database"
)

// RootFamilyKey identifies one root family of the Root Family quiz: an
// etymology origin of a notebook, (notebook, origin, language, sense).
type RootFamilyKey struct {
	NotebookID string
	Origin     string
	Language   string
	Sense      string
}

// Canonical is the ONE string form of the key that every write and every read
// of the family's series matches on (learning-history invariant L2): the
// notebook id as is, origin / language / sense trimmed and lowercased, joined
// by "|". Family building, round resolution, scheduling and exclusion all key
// families by it.
func (k RootFamilyKey) Canonical() string {
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	return strings.Join([]string{k.NotebookID, norm(k.Origin), norm(k.Language), norm(k.Sense)}, "|")
}

// RootFamilyLog is one graded attempt of a root family: one row per family per
// submitted round. It is the family's own spaced-repetition series and is
// never mixed with a word's learning logs.
type RootFamilyLog struct {
	UserID          int64
	Key             RootFamilyKey
	Status          string
	SortedCorrectly bool
	MeaningCorrect  bool
	MeaningAnswer   string
	Quality         int
	IntervalDays    int
	LearnedAt       time.Time
}

// RootFamilySkip is a root family the learner excluded from the quiz.
type RootFamilySkip struct {
	Key       RootFamilyKey
	SkippedAt time.Time
}

// RootFamilyRepository stores the Root Family quiz's per-family series and
// exclusions (root_family_logs / root_family_skips, migration 041).
type RootFamilyRepository interface {
	// FindLogs returns the user's logs of every family of notebookIDs.
	FindLogs(ctx context.Context, userID int64, notebookIDs []string) ([]RootFamilyLog, error)
	// FindSkips returns the user's excluded families of notebookIDs.
	FindSkips(ctx context.Context, userID int64, notebookIDs []string) ([]RootFamilySkip, error)
	// CreateLogs writes logs in one transaction: all of them or none.
	CreateLogs(ctx context.Context, logs []RootFamilyLog) error
	// Skip excludes a family for the user (idempotent).
	Skip(ctx context.Context, userID int64, key RootFamilyKey, at time.Time) error
	// Resume clears a family's exclusion; it reports false when the family was
	// not excluded (nothing changed).
	Resume(ctx context.Context, userID int64, key RootFamilyKey) (bool, error)
}

// DBRootFamilyRepository is the Postgres RootFamilyRepository.
type DBRootFamilyRepository struct {
	db *sqlx.DB
}

// NewDBRootFamilyRepository constructs the repository.
func NewDBRootFamilyRepository(db *sqlx.DB) *DBRootFamilyRepository {
	return &DBRootFamilyRepository{db: db}
}

type rootFamilyKeyRow struct {
	NotebookID string `db:"notebook_id"`
	Origin     string `db:"origin"`
	Language   string `db:"language"`
	Sense      string `db:"sense"`
}

func (r rootFamilyKeyRow) key() RootFamilyKey {
	return RootFamilyKey{NotebookID: r.NotebookID, Origin: r.Origin, Language: r.Language, Sense: r.Sense}
}

// FindLogs implements RootFamilyRepository.
func (r *DBRootFamilyRepository) FindLogs(ctx context.Context, userID int64, notebookIDs []string) ([]RootFamilyLog, error) {
	if len(notebookIDs) == 0 {
		return nil, nil
	}
	query, args, err := sqlx.In(`SELECT notebook_id, origin, language, sense, status, sorted_correctly, meaning_correct,
		       meaning_answer, quality, interval_days, learned_at
		FROM root_family_logs WHERE user_id = ? AND notebook_id IN (?) ORDER BY learned_at DESC, id DESC`, userID, notebookIDs)
	if err != nil {
		return nil, fmt.Errorf("build root family logs query: %w", err)
	}
	var rows []struct {
		rootFamilyKeyRow
		Status          string    `db:"status"`
		SortedCorrectly bool      `db:"sorted_correctly"`
		MeaningCorrect  bool      `db:"meaning_correct"`
		MeaningAnswer   string    `db:"meaning_answer"`
		Quality         int       `db:"quality"`
		IntervalDays    int       `db:"interval_days"`
		LearnedAt       time.Time `db:"learned_at"`
	}
	if err := r.db.SelectContext(ctx, &rows, r.db.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("select root family logs of user %d: %w", userID, err)
	}
	out := make([]RootFamilyLog, len(rows))
	for i, row := range rows {
		out[i] = RootFamilyLog{
			UserID: userID, Key: row.key(), Status: row.Status,
			SortedCorrectly: row.SortedCorrectly, MeaningCorrect: row.MeaningCorrect, MeaningAnswer: row.MeaningAnswer,
			Quality: row.Quality, IntervalDays: row.IntervalDays, LearnedAt: row.LearnedAt,
		}
	}
	return out, nil
}

// FindSkips implements RootFamilyRepository.
func (r *DBRootFamilyRepository) FindSkips(ctx context.Context, userID int64, notebookIDs []string) ([]RootFamilySkip, error) {
	if len(notebookIDs) == 0 {
		return nil, nil
	}
	query, args, err := sqlx.In(`SELECT notebook_id, origin, language, sense, skipped_at
		FROM root_family_skips WHERE user_id = ? AND notebook_id IN (?) ORDER BY id`, userID, notebookIDs)
	if err != nil {
		return nil, fmt.Errorf("build root family skips query: %w", err)
	}
	var rows []struct {
		rootFamilyKeyRow
		SkippedAt time.Time `db:"skipped_at"`
	}
	if err := r.db.SelectContext(ctx, &rows, r.db.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("select root family skips of user %d: %w", userID, err)
	}
	out := make([]RootFamilySkip, len(rows))
	for i, row := range rows {
		out[i] = RootFamilySkip{Key: row.key(), SkippedAt: row.SkippedAt}
	}
	return out, nil
}

var rootFamilyLogColumns = []string{
	"user_id", "family_key", "notebook_id", "origin", "language", "sense", "status",
	"sorted_correctly", "meaning_correct", "meaning_answer", "quality", "interval_days", "learned_at",
}

// CreateLogs implements RootFamilyRepository. A database error is
// RFQ-101; a write that stored fewer rows than asked is RFQ-102. Either way the
// transaction is rolled back, so nothing of the round is saved.
func (r *DBRootFamilyRepository) CreateLogs(ctx context.Context, logs []RootFamilyLog) error {
	if len(logs) == 0 {
		return nil
	}
	args := make([]any, 0, len(logs)*len(rootFamilyLogColumns))
	for _, l := range logs {
		args = append(args, l.UserID, l.Key.Canonical(), l.Key.NotebookID, l.Key.Origin, l.Key.Language, l.Key.Sense, l.Status,
			l.SortedCorrectly, l.MeaningCorrect, l.MeaningAnswer, l.Quality, l.IntervalDays, l.LearnedAt)
	}
	query := database.BuildMultiRowInsert("root_family_logs", rootFamilyLogColumns, len(logs))
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return apperr.Errorf(apperr.RootFamilySaveFailed, "insert %d root family logs of user %d: %w", len(logs), logs[0].UserID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return apperr.Errorf(apperr.RootFamilySaveFailed, "count inserted root family logs: %w", err)
		}
		if n != int64(len(logs)) {
			return apperr.Errorf(apperr.RootFamilySaveIncomplete, "inserted %d of %d root family logs of user %d", n, len(logs), logs[0].UserID)
		}
		return nil
	})
}

// Skip implements RootFamilyRepository.
func (r *DBRootFamilyRepository) Skip(ctx context.Context, userID int64, key RootFamilyKey, at time.Time) error {
	if _, err := r.db.ExecContext(ctx,
		`INSERT INTO root_family_skips (user_id, family_key, notebook_id, origin, language, sense, skipped_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (user_id, family_key) DO UPDATE SET skipped_at = EXCLUDED.skipped_at`,
		userID, key.Canonical(), key.NotebookID, key.Origin, key.Language, key.Sense, at); err != nil {
		return apperr.Errorf(apperr.RootFamilyExcludeFailed, "exclude root family %q for user %d: %w", key.Canonical(), userID, err)
	}
	return nil
}

// Resume implements RootFamilyRepository.
func (r *DBRootFamilyRepository) Resume(ctx context.Context, userID int64, key RootFamilyKey) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM root_family_skips WHERE user_id = $1 AND family_key = $2`, userID, key.Canonical())
	if err != nil {
		return false, apperr.Errorf(apperr.RootFamilyExcludeFailed, "resume root family %q for user %d: %w", key.Canonical(), userID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, apperr.Errorf(apperr.RootFamilyExcludeFailed, "count resumed root family %q: %w", key.Canonical(), err)
	}
	return n > 0, nil
}
