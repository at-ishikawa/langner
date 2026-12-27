package clicmd

import (
	"context"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/schemas"
)

// newestMigrationVersion is the highest NNN prefix among the embedded up files.
func newestMigrationVersion(t *testing.T) int {
	t.Helper()
	entries, err := fs.ReadDir(schemas.Migrations, "migrations")
	require.NoError(t, err)
	newest := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		v, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		require.NoError(t, err)
		newest = max(newest, v)
	}
	return newest
}

// TestRebuildSchemaViaSessionPooler_SharedPreviewStates_LivePostgres_Integration
// puts the database into the states the shared preview database is left in by
// other branches — a DIRTY version this branch doesn't have, and a leftover
// table that one of this branch's migrations creates — and checks the seed's
// rebuild recovers: every migration applied cleanly, this branch's tables in
// their real shape, and tables langner doesn't know about left untouched.
//
// Requires LANGNER_INTEGRATION_DB_URL; DROPs/recreates the public schema, so it
// must run isolated (own step or -p 1).
func TestRebuildSchemaViaSessionPooler_SharedPreviewStates_LivePostgres_Integration(t *testing.T) {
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

	// Another branch's table this branch doesn't know about.
	_, err = db.Exec(`CREATE TABLE other_branch_feature (user_id BIGINT REFERENCES users(id))`)
	require.NoError(t, err)
	// A leftover of one of this branch's tables in an older shape, and a
	// half-applied migration from a branch that is ahead.
	_, err = db.Exec(`DROP TABLE answer_grades; CREATE TABLE answer_grades (id INT)`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE schema_migrations SET version = 9999, dirty = true`)
	require.NoError(t, err)
	require.Error(t, database.Migrate(db, schemas.Migrations, "migrations"), "a forward-only migrate can't recover")

	require.NoError(t, rebuildSchemaViaSessionPooler(context.Background(), &config.Config{}, db))

	var version int
	var dirty bool
	require.NoError(t, db.QueryRow(`SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty))
	assert.Equal(t, newestMigrationVersion(t), version)
	assert.False(t, dirty)
	var hasGradedBy bool
	require.NoError(t, db.Get(&hasGradedBy,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'answer_grades' AND column_name = 'graded_by')`))
	assert.True(t, hasGradedBy, "answer_grades was rebuilt by its migration")
	var otherKept bool
	require.NoError(t, db.Get(&otherKept, `SELECT to_regclass('public.other_branch_feature') IS NOT NULL`))
	assert.True(t, otherKept, "the rebuild drops only langner's own tables")

	require.NoError(t, rebuildSchemaViaSessionPooler(context.Background(), &config.Config{}, db), "a second rebuild works too")
}
