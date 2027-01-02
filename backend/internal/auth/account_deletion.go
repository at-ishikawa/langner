package auth

import (
	"context"
	"fmt"
	"strings"

	"github.com/jmoiron/sqlx"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// PublishedNotebooksError is returned by DeleteAccount when the account owns
// notebooks published for everyone. Names are their display names (or ids).
type PublishedNotebooksError struct {
	Names []string
}

func (e *PublishedNotebooksError) Error() string {
	return fmt.Sprintf("the account owns published notebooks: %s", strings.Join(e.Names, ", "))
}

// DeleteAccount deletes a user and everything they own, in one transaction:
//
//   - their private notebooks with all their content
//     (notebook.DeleteNotebookRows);
//   - the user row, which deletes every per-user table with it (learning
//     history, skips, Roots logs, settings, library, highlights, LLM keys,
//     CLI sessions, graded answers — all ON DELETE CASCADE);
//   - the notes of those notebooks and highlights that nothing uses any more
//     (no notebook links them and no other user's learning history refers to
//     them), with their images, references and origin parts. Notes are shared
//     across notebooks, so a note another notebook or learner still uses stays.
//
// It refuses, deleting nothing, while the user owns a published notebook
// (*PublishedNotebooksError, code ACC-102): what happens to notebooks others
// study is decided separately.
func (r *UserRepository) DeleteAccount(ctx context.Context, userID int64) error {
	return database.RunInTx(ctx, r.db, func(ctx context.Context, tx *sqlx.Tx) error {
		var published []string
		if err := tx.SelectContext(ctx, &published,
			`SELECT COALESCE(NULLIF(display_name, ''), notebook_id) FROM notebooks
			 WHERE owner_user_id = $1 AND visibility <> 'private' ORDER BY 1`, userID); err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "list published notebooks: %w", err)
		}
		if len(published) > 0 {
			return &apperr.Error{Code: apperr.AccountDeletePublishedNotebooks, Err: &PublishedNotebooksError{Names: published}}
		}

		// The notes that may be left unused, gathered before their links go.
		var noteIDs []int64
		if err := tx.SelectContext(ctx, &noteIDs,
			`SELECT nn.note_id FROM notebook_notes nn
			   JOIN notebooks n ON n.notebook_id = nn.notebook_id
			  WHERE n.owner_user_id = $1
			 UNION
			 SELECT note_id FROM user_notebook_definitions WHERE user_id = $1 AND note_id IS NOT NULL`, userID); err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "list the account's notes: %w", err)
		}

		var owned []string
		if err := tx.SelectContext(ctx, &owned, `SELECT notebook_id FROM notebooks WHERE owner_user_id = $1`, userID); err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "list the account's notebooks: %w", err)
		}
		if err := notebook.DeleteNotebookRows(ctx, tx, owned); err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "delete the account's notebooks: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "delete user: %w", err)
		}
		if len(noteIDs) == 0 {
			return nil
		}

		var unused []int64
		query, args, err := sqlx.In(
			`SELECT id FROM notes n WHERE n.id IN (?)
			   AND NOT EXISTS (SELECT 1 FROM notebook_notes nn WHERE nn.note_id = n.id)
			   AND NOT EXISTS (SELECT 1 FROM learning_logs l WHERE l.note_id = n.id)
			   AND NOT EXISTS (SELECT 1 FROM user_notebook_definitions d WHERE d.note_id = n.id)`, noteIDs)
		if err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "build unused-notes query: %w", err)
		}
		if err := tx.SelectContext(ctx, &unused, tx.Rebind(query), args...); err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "find unused notes: %w", err)
		}
		if len(unused) == 0 {
			return nil
		}
		for _, table := range []string{"note_images", "note_references", "note_origin_parts"} {
			query, args, err := sqlx.In(`DELETE FROM `+table+` WHERE note_id IN (?)`, unused)
			if err != nil {
				return apperr.Errorf(apperr.AccountDeleteFailed, "build %s delete: %w", table, err)
			}
			if _, err := tx.ExecContext(ctx, tx.Rebind(query), args...); err != nil {
				return apperr.Errorf(apperr.AccountDeleteFailed, "delete %s: %w", table, err)
			}
		}
		query, args, err = sqlx.In(`DELETE FROM notes WHERE id IN (?)`, unused)
		if err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "build notes delete: %w", err)
		}
		if _, err := tx.ExecContext(ctx, tx.Rebind(query), args...); err != nil {
			return apperr.Errorf(apperr.AccountDeleteFailed, "delete unused notes: %w", err)
		}
		return nil
	})
}
