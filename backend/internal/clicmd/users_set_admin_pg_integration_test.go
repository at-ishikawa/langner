package clicmd

import (
	"context"
	"os"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/schemas"
)

// TestSetAdmin_LivePostgres_Integration pins that `langner-admin users
// set-admin <username>` marks a real account the admin and --off clears it,
// and that it refuses an unknown username and a tooling account.
//
// Requires LANGNER_INTEGRATION_DB_URL; DROPs/recreates the public schema, so it
// must run isolated (own step or -p 1).
func TestSetAdmin_LivePostgres_Integration(t *testing.T) {
	dsn := os.Getenv("LANGNER_INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("LANGNER_INTEGRATION_DB_URL not set")
	}
	db, err := sqlx.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))
	ctx := context.Background()

	real := seedIntegrationUser(t, db, "google|admin-real-sub")
	seedIntegrationUser(t, db, "e2e-test|tool@example.com")
	isAdmin := func(id int64) bool {
		var admin bool
		require.NoError(t, db.Get(&admin, `SELECT is_admin FROM users WHERE id = $1`, id))
		return admin
	}
	assert.False(t, isAdmin(real), "accounts are not admins by default")

	require.NoError(t, setAdmin(ctx, db, "google|admin-real-sub", true))
	assert.True(t, isAdmin(real))
	require.NoError(t, setAdmin(ctx, db, "google|admin-real-sub", false))
	assert.False(t, isAdmin(real))

	err = setAdmin(ctx, db, "e2e-test|tool@example.com", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tooling account")
	err = setAdmin(ctx, db, "nobody", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `no account is named "nobody"`)
	assert.Equal(t, 0, func() int {
		var n int
		require.NoError(t, db.Get(&n, `SELECT count(*) FROM users WHERE is_admin`))
		return n
	}())
}
