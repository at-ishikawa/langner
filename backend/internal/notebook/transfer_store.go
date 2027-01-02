package notebook

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/database"
)

// TransferStore hands notebooks to new owners: at once to the admin account
// (users.is_admin), or through a request (notebook_transfers) the new owner
// accepts or declines. Every error carries an NBT code.
type TransferStore struct {
	db *sqlx.DB
}

// NewTransferStore builds a TransferStore.
func NewTransferStore(db *sqlx.DB) *TransferStore {
	return &TransferStore{db: db}
}

// NotebookTransfer is one pending request to hand a notebook to another user.
type NotebookTransfer struct {
	NotebookID   string    `db:"notebook_id"`
	NotebookName string    `db:"notebook_name"`
	FromUsername string    `db:"from_username"`
	ToUsername   string    `db:"to_username"`
	CreatedAt    time.Time `db:"created_at"`
}

// TransferResult says what TransferNotebook did: Transferred is true when the
// notebook changed owner at once (to the admin), false when a request now
// waits for ToUsername to accept.
type TransferResult struct {
	ToUsername  string
	Transferred bool
}

// TransferNotebook hands notebookID, owned by fromUserID, to the admin
// (toAdmin) or to the user named toUsername. The admin takes it at once; a
// named user gets a request, which replaces any earlier request for the
// notebook.
func (s *TransferStore) TransferNotebook(ctx context.Context, notebookID string, fromUserID int64, toUsername string, toAdmin bool) (TransferResult, error) {
	var result TransferResult
	err := database.RunInTx(ctx, s.db, func(ctx context.Context, tx *sqlx.Tx) error {
		if err := requireOwner(ctx, tx, notebookID, fromUserID); err != nil {
			return err
		}
		var to struct {
			ID       int64  `db:"id"`
			Username string `db:"username"`
		}
		if toAdmin {
			err := tx.GetContext(ctx, &to, `SELECT id, username FROM users WHERE is_admin ORDER BY id LIMIT 1`)
			if errors.Is(err, sql.ErrNoRows) {
				return apperr.Errorf(apperr.NotebookTransferNoAdmin, "no account is the admin")
			}
			if err != nil {
				return apperr.Errorf(apperr.NotebookTransferFailed, "find the admin: %w", err)
			}
		} else {
			err := tx.GetContext(ctx, &to, `SELECT id, username FROM users WHERE username = $1`, toUsername)
			if errors.Is(err, sql.ErrNoRows) {
				return apperr.Errorf(apperr.NotebookTransferUnknownUser, "no account is named %q", toUsername)
			}
			if err != nil {
				return apperr.Errorf(apperr.NotebookTransferFailed, "find user %q: %w", toUsername, err)
			}
		}
		if to.ID == fromUserID {
			return apperr.Errorf(apperr.NotebookTransferToSelf, "user %d already owns %s", fromUserID, notebookID)
		}
		result.ToUsername = to.Username
		if toAdmin {
			result.Transferred = true
			return setOwner(ctx, tx, notebookID, to.ID)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO notebook_transfers (notebook_id, from_user_id, to_user_id) VALUES ($1, $2, $3)
			 ON CONFLICT (notebook_id) DO UPDATE SET from_user_id = EXCLUDED.from_user_id,
			   to_user_id = EXCLUDED.to_user_id, created_at = CURRENT_TIMESTAMP`,
			notebookID, fromUserID, to.ID); err != nil {
			return apperr.Errorf(apperr.NotebookTransferFailed, "request transfer of %s: %w", notebookID, err)
		}
		return nil
	})
	return result, err
}

// ListTransfers returns the pending requests userID received (incoming) and
// sent (outgoing), oldest first.
func (s *TransferStore) ListTransfers(ctx context.Context, userID int64) (incoming, outgoing []NotebookTransfer, err error) {
	const query = `SELECT t.notebook_id, COALESCE(NULLIF(n.display_name, ''), t.notebook_id) AS notebook_name,
		       f.username AS from_username, u.username AS to_username, t.created_at
		  FROM notebook_transfers t
		  JOIN notebooks n ON n.notebook_id = t.notebook_id
		  JOIN users f ON f.id = t.from_user_id
		  JOIN users u ON u.id = t.to_user_id
		 WHERE t.%s = $1 ORDER BY t.created_at, t.notebook_id`
	if err := s.db.SelectContext(ctx, &incoming, fmt.Sprintf(query, "to_user_id"), userID); err != nil {
		return nil, nil, apperr.Errorf(apperr.NotebookTransferFailed, "list incoming transfers: %w", err)
	}
	if err := s.db.SelectContext(ctx, &outgoing, fmt.Sprintf(query, "from_user_id"), userID); err != nil {
		return nil, nil, apperr.Errorf(apperr.NotebookTransferFailed, "list outgoing transfers: %w", err)
	}
	return incoming, outgoing, nil
}

// RespondToTransfer answers the request for notebookID sent to userID: accept
// makes userID the owner, decline drops the request. A request whose sender no
// longer owns the notebook is dropped with NBT-108.
func (s *TransferStore) RespondToTransfer(ctx context.Context, notebookID string, userID int64, accept bool) error {
	var stale bool
	err := database.RunInTx(ctx, s.db, func(ctx context.Context, tx *sqlx.Tx) error {
		var from int64
		err := tx.GetContext(ctx, &from,
			`SELECT from_user_id FROM notebook_transfers WHERE notebook_id = $1 AND to_user_id = $2 FOR UPDATE`, notebookID, userID)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.Errorf(apperr.NotebookTransferNoRequest, "user %d has no request for %s", userID, notebookID)
		}
		if err != nil {
			return apperr.Errorf(apperr.NotebookTransferFailed, "load transfer of %s: %w", notebookID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM notebook_transfers WHERE notebook_id = $1`, notebookID); err != nil {
			return apperr.Errorf(apperr.NotebookTransferFailed, "drop transfer of %s: %w", notebookID, err)
		}
		if !accept {
			return nil
		}
		var owner sql.NullInt64
		if err := tx.GetContext(ctx, &owner, `SELECT owner_user_id FROM notebooks WHERE notebook_id = $1 FOR UPDATE`, notebookID); err != nil {
			return apperr.Errorf(apperr.NotebookTransferFailed, "load owner of %s: %w", notebookID, err)
		}
		if !owner.Valid || owner.Int64 != from {
			// Keep the request's removal: it can never be accepted.
			stale = true
			return nil
		}
		return setOwner(ctx, tx, notebookID, userID)
	})
	if err == nil && stale {
		return apperr.Errorf(apperr.NotebookTransferStale, "the sender of the request for %s no longer owns it", notebookID)
	}
	return err
}

// CancelTransfer withdraws the request for notebookID that userID sent.
func (s *TransferStore) CancelTransfer(ctx context.Context, notebookID string, userID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM notebook_transfers WHERE notebook_id = $1 AND from_user_id = $2`, notebookID, userID)
	if err != nil {
		return apperr.Errorf(apperr.NotebookTransferFailed, "cancel transfer of %s: %w", notebookID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperr.Errorf(apperr.NotebookTransferNoRequest, "user %d sent no request for %s", userID, notebookID)
	}
	return nil
}

// requireOwner checks that notebookID exists and userID owns it.
func requireOwner(ctx context.Context, tx *sqlx.Tx, notebookID string, userID int64) error {
	var owner sql.NullInt64
	err := tx.GetContext(ctx, &owner, `SELECT owner_user_id FROM notebooks WHERE notebook_id = $1 FOR UPDATE`, notebookID)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.Errorf(apperr.NotebookTransferNotFound, "notebook %s not found", notebookID)
	}
	if err != nil {
		return apperr.Errorf(apperr.NotebookTransferFailed, "load owner of %s: %w", notebookID, err)
	}
	if !owner.Valid || owner.Int64 != userID {
		return apperr.Errorf(apperr.NotebookTransferNotOwner, "user %d is not the owner of %s", userID, notebookID)
	}
	return nil
}

// setOwner makes userID the notebook's owner and drops any pending request for
// it. Visibility is kept.
func setOwner(ctx context.Context, tx *sqlx.Tx, notebookID string, userID int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE notebooks SET owner_user_id = $2 WHERE notebook_id = $1`, notebookID, userID); err != nil {
		return apperr.Errorf(apperr.NotebookTransferFailed, "set owner of %s: %w", notebookID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM notebook_transfers WHERE notebook_id = $1`, notebookID); err != nil {
		return apperr.Errorf(apperr.NotebookTransferFailed, "drop transfer of %s: %w", notebookID, err)
	}
	return nil
}
