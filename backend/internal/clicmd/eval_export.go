package clicmd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// exportPageSize is how many recorded answers the export reads per query.
const exportPageSize = 500

// exportFileHeader opens every exported case file.
const exportFileHeader = `# PRIVATE: grader cases exported from a learner's own answers and notebook
# content. Keep this file out of the repository (see .gitignore: grader-eval-private/).
`

func newEvalExportCommand() *cobra.Command {
	opts := exportCasesOptions{pageSize: exportPageSize}
	var user, since, outPath string
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export a learner's recorded answers as a grader case file (private data)",
		Long: `Read a learner's recorded answers (read-only) and write them as a case file for
'langner-admin eval grader'. Each case's expected verdict is the final verdict
of the answer: the learner's Mark as correct / incorrect when they used it,
else the verdict the answer was saved with. Answers with nothing to grade —
"Don't know", empty answers, Roots families none of whose groups matched, and
words with no meaning in the notebook — are left out.

The file holds the learner's own answers and notebook content: it is PRIVATE
and must never be committed. --out is required; write it outside the
repository, or into grader-eval-private/, which .gitignore excludes.

Without --user, the learner is the one 'langner login' is signed in as (as
'langner whoami' shows it).`,
		Example: `  langner-admin eval export --overridden-only --out grader-eval-private/overrides.yml
  langner-admin eval export --user my-handle --since 2026-12-01 --out ~/grader-cases.yml`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if outPath == "" {
				return errors.New("--out is required: the export is private, so name a file outside the repository or in grader-eval-private/")
			}
			var err error
			if opts.since, err = parseSince(since); err != nil {
				return err
			}
			_, db, err := openConfigAndDB()
			if err != nil {
				return err
			}
			defer func() { _ = db.Close() }()
			ctx := cmd.Context()
			if user, err = learnerOrSignedIn(ctx, user, cmd.ErrOrStderr()); err != nil {
				return err
			}
			if opts.userID, err = resolveUser(ctx, db, user); err != nil {
				return err
			}
			// 0600: the file holds the learner's own notebook content.
			f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return fmt.Errorf("create %s: %w", outPath, err)
			}
			n, err := exportCases(ctx, learning.NewDBAnswerGradeRepository(db), opts, f)
			if closeErr := f.Close(); err == nil && closeErr != nil {
				err = fmt.Errorf("close %s: %w", outPath, closeErr)
			}
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Wrote %d case(s) to %s (private: do not commit it).\n", n, outPath)
			return err
		},
	}
	cmd.Flags().StringVar(&user, "user", "", "the learner: a username or a user id (default: the user 'langner login' is signed in as)")
	cmd.Flags().StringVar(&since, "since", "", "only answers recorded on or after this date (YYYY-MM-DD)")
	cmd.Flags().BoolVar(&opts.overriddenOnly, "overridden-only", false, "only answers the learner marked correct or incorrect")
	cmd.Flags().StringVar(&outPath, "out", "", "case file to write (required; private data, keep it out of the repository)")
	return cmd
}

type exportCasesOptions struct {
	userID         int64
	since          time.Time
	overriddenOnly bool
	pageSize       int
}

// parseSince parses a --since date (YYYY-MM-DD); empty is the zero time.
func parseSince(since string) (time.Time, error) {
	if since == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse("2006-01-02", since)
	if err != nil {
		return time.Time{}, fmt.Errorf("--since must be YYYY-MM-DD: %w", err)
	}
	return t, nil
}

// learnerOrSignedIn returns user or, when it is empty, the username
// 'langner login' is signed in as, telling w where that came from.
func learnerOrSignedIn(ctx context.Context, user string, w io.Writer) (string, error) {
	if user != "" {
		return user, nil
	}
	username, server, err := signedInUsername(ctx, "")
	if err != nil {
		return "", fmt.Errorf("no --user given, and the signed-in user can't be used: %w", err)
	}
	if _, err := fmt.Fprintf(w, "Learner: %s, signed in to %s with 'langner login' (pass --user to choose another).\n", username, server); err != nil {
		return "", err
	}
	return username, nil
}

// resolveUser returns the id of the user named by a username or an id; a
// number is taken as an id.
func resolveUser(ctx context.Context, db *sqlx.DB, user string) (int64, error) {
	query, arg := `SELECT id FROM users WHERE username = $1`, any(user)
	if id, err := strconv.ParseInt(user, 10, 64); err == nil {
		query, arg = `SELECT id FROM users WHERE id = $1`, id
	}
	var id int64
	if err := db.GetContext(ctx, &id, query, arg); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("no user %q (a username or a user id)", user)
		}
		return 0, fmt.Errorf("look up user %q: %w", user, err)
	}
	return id, nil
}

// exportCases writes opts.userID's recorded answers to w as a case file,
// reading them page by page, and returns how many cases it wrote.
func exportCases(ctx context.Context, repo learning.AnswerGradeRepository, opts exportCasesOptions, w io.Writer) (int, error) {
	if _, err := io.WriteString(w, exportFileHeader); err != nil {
		return 0, fmt.Errorf("write case file: %w", err)
	}
	written := 0
	err := forEachRecordedCasePage(ctx, repo, opts, func(cases []quiz.EvalCase) error {
		// Each page is a run of YAML list items; together they are one list.
		data, err := yaml.Marshal(cases)
		if err != nil {
			return fmt.Errorf("encode cases: %w", err)
		}
		if _, err := w.Write(data); err != nil {
			return fmt.Errorf("write case file: %w", err)
		}
		written += len(cases)
		return nil
	})
	if err != nil {
		return written, err
	}
	if written == 0 {
		if _, err := io.WriteString(w, "[]\n"); err != nil {
			return 0, fmt.Errorf("write case file: %w", err)
		}
	}
	return written, nil
}

// recordedCases returns opts.userID's recorded answers as cases, the same
// cases exportCases writes.
func recordedCases(ctx context.Context, repo learning.AnswerGradeRepository, opts exportCasesOptions) ([]quiz.EvalCase, error) {
	var all []quiz.EvalCase
	err := forEachRecordedCasePage(ctx, repo, opts, func(cases []quiz.EvalCase) error {
		all = append(all, cases...)
		return nil
	})
	return all, err
}

// forEachRecordedCasePage reads opts.userID's recorded answers page by page
// and calls fn with the cases of each page that has any.
func forEachRecordedCasePage(ctx context.Context, repo learning.AnswerGradeRepository, opts exportCasesOptions, fn func([]quiz.EvalCase) error) error {
	q := learning.AnswerGradeQuery{UserID: opts.userID, Since: opts.since, OverriddenOnly: opts.overriddenOnly, Limit: opts.pageSize}
	for {
		page, err := repo.FindPage(ctx, q)
		if err != nil {
			return err
		}
		var cases []quiz.EvalCase
		for _, g := range page {
			if c, ok := evalCaseOf(g); ok {
				cases = append(cases, c)
			}
		}
		if len(cases) > 0 {
			if err := fn(cases); err != nil {
				return err
			}
		}
		if len(page) < q.Limit {
			return nil
		}
		last := page[len(page)-1]
		q.After = learning.AnswerGradeCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
}

// evalCaseOf is the case of a recorded answer, expected to get the answer's
// final verdict. ok is false for an answer with nothing to grade or nothing
// to grade it against.
func evalCaseOf(g learning.AnswerGrade) (quiz.EvalCase, bool) {
	switch g.GradedBy {
	case learning.GradedBySkipped, learning.GradedByEmptyAnswer, learning.GradedByNoGroup:
		return quiz.EvalCase{}, false
	}
	// A word with no meaning in the notebook gives a case nothing to be
	// graded against (EvalCase.Validate rejects it).
	if strings.TrimSpace(g.ReferenceMeaning) == "" {
		return quiz.EvalCase{}, false
	}
	expected := g.FinalCorrect
	c := quiz.EvalCase{
		QuizType: g.QuizType, Expression: g.Expression, Language: g.OriginLanguage, Meaning: g.ReferenceMeaning,
		Contexts: g.Contexts, Answer: g.Answer, Expected: &expected, Note: exportNote(g),
	}
	if g.QuizType == learning.AnswerQuizReverse {
		c.AcceptedForms = g.AcceptedForms
		c.AcceptSynonym = g.FirstAnswer != ""
	}
	return c, true
}

// exportNote describes where a case came from: when it was answered, what
// graded it and what it said, the override, and a synonym retry's first answer.
func exportNote(g learning.AnswerGrade) string {
	parts := []string{"answered " + g.CreatedAt.Format("2006-01-02")}
	graded := "graded by " + g.GradedBy
	if g.GradedBy == learning.GradedByModel {
		grader := g.Provider + " " + g.Model
		if g.PromptVersion != "" {
			grader += ", prompt " + g.PromptVersion
		}
		graded += " (" + grader + ")"
	}
	verdict := verdictWord(g.GraderCorrect)
	if g.GraderClassification != "" {
		verdict = g.GraderClassification
	}
	parts = append(parts, fmt.Sprintf("%s: %s", graded, verdict))
	if g.OverriddenAt != nil {
		parts = append(parts, "marked "+verdictWord(g.FinalCorrect)+" by the learner")
	}
	if g.FirstAnswer != "" {
		parts = append(parts, fmt.Sprintf("first answer %q was a synonym", g.FirstAnswer))
	}
	if g.OriginSense != "" {
		parts = append(parts, "sense "+g.OriginSense)
	}
	return strings.Join(parts, "; ")
}
