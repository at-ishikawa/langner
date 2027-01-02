package clicmd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jmoiron/sqlx"
	"github.com/spf13/cobra"
)

// NewUsersCommand builds `langner-admin users` (account administration).
func NewUsersCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "users",
		Short: "Account administration",
	}
	cmd.AddCommand(newUsersSetAdminCommand())
	return cmd
}

func newUsersSetAdminCommand() *cobra.Command {
	var off bool
	cmd := &cobra.Command{
		Use:   "set-admin <username>",
		Short: "Make an account the admin (or, with --off, no longer the admin)",
		Long: `Make an account the admin, named by its username (shown in the web app's
Settings; accounts store no email). The admin takes over notebooks their owners
hand to it with 'langner notebooks transfer <id> --admin' — for example a
published notebook other learners study whose owner is deleting their account.

The account must be a real Google sign-in, not a tooling account. If several
accounts are admins, the one created first takes over handed notebooks.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, db, err := openConfigAndDB()
			if err != nil {
				return err
			}
			defer func() { _ = db.Close() }()
			if err := setAdmin(cmd.Context(), db, args[0], !off); err != nil {
				return err
			}
			if off {
				fmt.Printf("%s is no longer the admin\n", args[0])
			} else {
				fmt.Printf("%s is now the admin\n", args[0])
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&off, "off", false, "remove the admin flag instead")
	return cmd
}

// setAdmin sets users.is_admin of the account named username. It rejects an
// unknown username and, when granting, a tooling account nobody signs in as.
func setAdmin(ctx context.Context, db *sqlx.DB, username string, admin bool) error {
	var sub string
	if err := db.GetContext(ctx, &sub, `SELECT google_sub FROM users WHERE username = $1`, username); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("no account is named %q — the username is shown in that account's Settings", username)
		}
		return fmt.Errorf("look up %q: %w", username, err)
	}
	if admin && strings.HasPrefix(sub, toolingSubPrefix) {
		return fmt.Errorf("%q is a tooling account, not a Google sign-in — name a real account", username)
	}
	if _, err := db.ExecContext(ctx, `UPDATE users SET is_admin = $2 WHERE username = $1`, username, admin); err != nil {
		return fmt.Errorf("set admin of %q: %w", username, err)
	}
	return nil
}
