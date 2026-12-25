package learning

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
)

// Quiz types of a recorded answer grade (answer_grades.quiz_type).
const (
	AnswerQuizStandard   = "standard"
	AnswerQuizReverse    = "reverse"
	AnswerQuizSentence   = "sentence"
	AnswerQuizRootFamily = "root_family"
)

// How an answer was graded (answer_grades.graded_by): by the model, or by a
// deterministic rule without asking it.
const (
	GradedByModel = "model"
	// GradedByMatcher is the reverse matcher: the answer was certainly one of
	// the card's forms, or certainly a misspelling of one.
	GradedByMatcher = "matcher"
	// GradedByEmptyAnswer is an empty answer, a miss.
	GradedByEmptyAnswer = "empty_answer"
	// GradedBySkipped is "Don't know", a miss.
	GradedBySkipped = "skipped"
	// GradedByNoGroup is a Roots family none of whose groups matched, so its
	// meaning was not graded.
	GradedByNoGroup = "no_group"
)

// AnswerGrade is one graded answer of a normal quiz, linked to the attempt it
// grades (migration 045).
type AnswerGrade struct {
	ID         int64
	UserID     int64
	QuizType   string
	NotebookID string
	// Expression is the item: the word, or a Roots family's origin with its
	// OriginLanguage and OriginSense.
	Expression     string
	OriginLanguage string
	OriginSense    string
	// ReferenceMeaning, AcceptedForms and Contexts are what the answer was
	// graded against.
	ReferenceMeaning string
	AcceptedForms    []string
	Contexts         []string
	Answer           string
	// FirstAnswer is a Meaning → Word answer classified as a synonym, before
	// the retry that is Answer.
	FirstAnswer string
	// GradedBy is GradedByModel or the deterministic rule; the Grader* fields
	// are that grader's verdict.
	GradedBy             string
	GraderCorrect        bool
	GraderClassification string
	GraderReason         string
	Provider             string
	Model                string
	PromptVersion        string
	// GradedCorrect is the verdict the attempt was saved with; FinalCorrect
	// is that, or the learner's override while OverriddenAt is set.
	GradedCorrect bool
	FinalCorrect  bool
	OverriddenAt  *time.Time
	Attempt       AttemptRef
	CreatedAt     time.Time
}

// AttemptRef names the attempt a grade belongs to: its learning_logs row, or
// for a Roots family its root_family_logs row.
type AttemptRef struct {
	LearningLogID   int64
	RootFamilyLogID int64
}

// AnswerGradeQuery selects one page of a user's grades, oldest first.
type AnswerGradeQuery struct {
	UserID int64
	// Since keeps grades created at or after it; zero keeps all.
	Since          time.Time
	OverriddenOnly bool
	// After is the last grade of the previous page; zero for the first page.
	After AnswerGradeCursor
	Limit int
}

// AnswerGradeCursor is the position of a grade in the (created_at, id) order.
type AnswerGradeCursor struct {
	CreatedAt time.Time
	ID        int64
}

// MaxAnswerGradePage caps one page of FindPage.
const MaxAnswerGradePage = 1000

// AnswerGradeRepository stores the graded answers (answer_grades).
type AnswerGradeRepository interface {
	// Create writes g and returns its id.
	Create(ctx context.Context, g AnswerGrade) (int64, error)
	// SetOverride records the learner's verdict on the grade of attempt; it
	// reports false when the attempt has no grade.
	SetOverride(ctx context.Context, userID int64, attempt AttemptRef, correct bool, at time.Time) (bool, error)
	// ClearOverride restores the graded verdict of attempt (Undo); it reports
	// false when the attempt has no grade.
	ClearOverride(ctx context.Context, userID int64, attempt AttemptRef) (bool, error)
	// FindPage returns one page of q.UserID's grades in (created_at, id)
	// order, at most q.Limit (1..MaxAnswerGradePage) rows.
	FindPage(ctx context.Context, q AnswerGradeQuery) ([]AnswerGrade, error)
}

// DBAnswerGradeRepository is the Postgres AnswerGradeRepository.
type DBAnswerGradeRepository struct {
	db *sqlx.DB
}

// NewDBAnswerGradeRepository constructs the repository.
func NewDBAnswerGradeRepository(db *sqlx.DB) *DBAnswerGradeRepository {
	return &DBAnswerGradeRepository{db: db}
}

// nullID is id as a query argument, or NULL when there is none. It is a plain
// int64 or nil — not sql.NullInt64, which pgx cannot encode in the
// QueryExecModeExec mode production connects with (see database.dsn).
func nullID(id int64) any {
	if id > 0 {
		return id
	}
	return nil
}

func textArray(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Create implements AnswerGradeRepository.
func (r *DBAnswerGradeRepository) Create(ctx context.Context, g AnswerGrade) (int64, error) {
	var id int64
	err := r.db.GetContext(ctx, &id, `INSERT INTO answer_grades (
			user_id, quiz_type, notebook_id, expression, origin_language, origin_sense,
			reference_meaning, accepted_forms, contexts, answer, first_answer,
			graded_by, grader_correct, grader_classification, grader_reason,
			provider, model, prompt_version, graded_correct, final_correct,
			learning_log_id, root_family_log_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $19, $20, $21)
		RETURNING id`,
		g.UserID, g.QuizType, g.NotebookID, g.Expression, g.OriginLanguage, g.OriginSense,
		g.ReferenceMeaning, textArray(g.AcceptedForms), textArray(g.Contexts), g.Answer, g.FirstAnswer,
		g.GradedBy, g.GraderCorrect, g.GraderClassification, g.GraderReason,
		g.Provider, g.Model, g.PromptVersion, g.GradedCorrect,
		nullID(g.Attempt.LearningLogID), nullID(g.Attempt.RootFamilyLogID))
	if err != nil {
		return 0, fmt.Errorf("insert answer grade of user %d (attempt %+v): %w", g.UserID, g.Attempt, err)
	}
	return id, nil
}

// attemptWhere is the WHERE clause naming attempt's grade, with its arguments
// after userID.
func attemptWhere(userID int64, attempt AttemptRef) (string, []any, error) {
	switch {
	case attempt.LearningLogID > 0:
		return `user_id = $1 AND learning_log_id = $2`, []any{userID, attempt.LearningLogID}, nil
	case attempt.RootFamilyLogID > 0:
		return `user_id = $1 AND root_family_log_id = $2`, []any{userID, attempt.RootFamilyLogID}, nil
	}
	return "", nil, fmt.Errorf("answer grade attempt names no log: %+v", attempt)
}

// SetOverride implements AnswerGradeRepository.
func (r *DBAnswerGradeRepository) SetOverride(ctx context.Context, userID int64, attempt AttemptRef, correct bool, at time.Time) (bool, error) {
	where, args, err := attemptWhere(userID, attempt)
	if err != nil {
		return false, err
	}
	n := len(args)
	query := fmt.Sprintf(`UPDATE answer_grades SET final_correct = $%d, overridden_at = $%d WHERE %s`, n+1, n+2, where)
	return r.update(ctx, query, append(args, correct, at), attempt)
}

// ClearOverride implements AnswerGradeRepository.
func (r *DBAnswerGradeRepository) ClearOverride(ctx context.Context, userID int64, attempt AttemptRef) (bool, error) {
	where, args, err := attemptWhere(userID, attempt)
	if err != nil {
		return false, err
	}
	return r.update(ctx, `UPDATE answer_grades SET final_correct = graded_correct, overridden_at = NULL WHERE `+where, args, attempt)
}

func (r *DBAnswerGradeRepository) update(ctx context.Context, query string, args []any, attempt AttemptRef) (bool, error) {
	res, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("update answer grade of attempt %+v: %w", attempt, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count updated answer grades of attempt %+v: %w", attempt, err)
	}
	return n > 0, nil
}

type answerGradeRow struct {
	ID                   int64         `db:"id"`
	UserID               int64         `db:"user_id"`
	QuizType             string        `db:"quiz_type"`
	NotebookID           string        `db:"notebook_id"`
	Expression           string        `db:"expression"`
	OriginLanguage       string        `db:"origin_language"`
	OriginSense          string        `db:"origin_sense"`
	ReferenceMeaning     string        `db:"reference_meaning"`
	AcceptedForms        jsonStrings   `db:"accepted_forms"`
	Contexts             jsonStrings   `db:"contexts"`
	Answer               string        `db:"answer"`
	FirstAnswer          string        `db:"first_answer"`
	GradedBy             string        `db:"graded_by"`
	GraderCorrect        bool          `db:"grader_correct"`
	GraderClassification string        `db:"grader_classification"`
	GraderReason         string        `db:"grader_reason"`
	Provider             string        `db:"provider"`
	Model                string        `db:"model"`
	PromptVersion        string        `db:"prompt_version"`
	GradedCorrect        bool          `db:"graded_correct"`
	FinalCorrect         bool          `db:"final_correct"`
	OverriddenAt         sql.NullTime  `db:"overridden_at"`
	LearningLogID        sql.NullInt64 `db:"learning_log_id"`
	RootFamilyLogID      sql.NullInt64 `db:"root_family_log_id"`
	CreatedAt            time.Time     `db:"created_at"`
}

func (row answerGradeRow) grade() AnswerGrade {
	g := AnswerGrade{
		ID: row.ID, UserID: row.UserID, QuizType: row.QuizType, NotebookID: row.NotebookID,
		Expression: row.Expression, OriginLanguage: row.OriginLanguage, OriginSense: row.OriginSense,
		ReferenceMeaning: row.ReferenceMeaning, AcceptedForms: row.AcceptedForms, Contexts: row.Contexts,
		Answer: row.Answer, FirstAnswer: row.FirstAnswer,
		GradedBy: row.GradedBy, GraderCorrect: row.GraderCorrect, GraderClassification: row.GraderClassification, GraderReason: row.GraderReason,
		Provider: row.Provider, Model: row.Model, PromptVersion: row.PromptVersion,
		GradedCorrect: row.GradedCorrect, FinalCorrect: row.FinalCorrect,
		Attempt:   AttemptRef{LearningLogID: row.LearningLogID.Int64, RootFamilyLogID: row.RootFamilyLogID.Int64},
		CreatedAt: row.CreatedAt,
	}
	if row.OverriddenAt.Valid {
		at := row.OverriddenAt.Time
		g.OverriddenAt = &at
	}
	return g
}

// FindPage implements AnswerGradeRepository.
func (r *DBAnswerGradeRepository) FindPage(ctx context.Context, q AnswerGradeQuery) ([]AnswerGrade, error) {
	if q.Limit < 1 || q.Limit > MaxAnswerGradePage {
		return nil, fmt.Errorf("answer grade page size %d is not within 1..%d", q.Limit, MaxAnswerGradePage)
	}
	var rows []answerGradeRow
	if err := r.db.SelectContext(ctx, &rows, `SELECT id, user_id, quiz_type, notebook_id, expression, origin_language, origin_sense,
			reference_meaning, to_json(accepted_forms) AS accepted_forms, to_json(contexts) AS contexts, answer, first_answer,
			graded_by, grader_correct, grader_classification, grader_reason, provider, model, prompt_version,
			graded_correct, final_correct, overridden_at, learning_log_id, root_family_log_id, created_at
		FROM answer_grades
		WHERE user_id = $1 AND created_at >= $2 AND (NOT $3 OR overridden_at IS NOT NULL)
		  AND (created_at, id) > ($4, $5)
		ORDER BY created_at, id
		LIMIT $6`,
		q.UserID, q.Since, q.OverriddenOnly, q.After.CreatedAt, q.After.ID, q.Limit); err != nil {
		return nil, fmt.Errorf("select answer grades of user %d: %w", q.UserID, err)
	}
	out := make([]AnswerGrade, len(rows))
	for i, row := range rows {
		out[i] = row.grade()
	}
	return out, nil
}

// jsonStrings scans a JSON array of strings (a TEXT[] column read with
// to_json).
type jsonStrings []string

func (s *jsonStrings) Scan(src any) error {
	var data []byte
	switch v := src.(type) {
	case nil:
		*s = nil
		return nil
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return fmt.Errorf("jsonStrings: unsupported %T", src)
	}
	var out []string
	if err := json.Unmarshal(data, &out); err != nil {
		return fmt.Errorf("jsonStrings: %w", err)
	}
	if len(out) == 0 {
		out = nil
	}
	*s = out
	return nil
}
