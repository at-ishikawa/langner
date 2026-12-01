package database

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func migrationSet(versions ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for _, v := range versions {
		fsys["migrations/"+v+"_t.up.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE t" + v + " (id int);")}
		fsys["migrations/"+v+"_t.down.sql"] = &fstest.MapFile{Data: []byte("DROP TABLE t" + v + ";")}
	}
	return fsys
}

// The shared preview DB can be at a version another branch added (here 3,
// from a branch with 1-3) that this branch's set (1, 2, 4) doesn't contain:
// MigrateUpAllowAhead still applies this branch's newer migration.
func TestMigrateUpAllowAhead_DBVersionNotInSet_LivePostgres_Integration(t *testing.T) {
	db := openDriftTestDB(t)
	require.NoError(t, Migrate(db, migrationSet("1", "2", "3"), "migrations"))

	require.NoError(t, MigrateUpAllowAhead(db, migrationSet("1", "2", "4"), "migrations"))

	var version int
	var dirty bool
	require.NoError(t, db.QueryRow(`SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty))
	assert.Equal(t, 4, version)
	assert.False(t, dirty)
	var exists bool
	require.NoError(t, db.Get(&exists, `SELECT to_regclass('public.t4') IS NOT NULL`))
	assert.True(t, exists, "the newer migration ran")

	require.NoError(t, MigrateUpAllowAhead(db, migrationSet("1", "2", "4"), "migrations"), "a second run is a no-op")
}

// A newer migration that fails stops the run with an error; it is not recorded.
func TestMigrateUpAllowAhead_FailingMigrationFails_LivePostgres_Integration(t *testing.T) {
	db := openDriftTestDB(t)
	require.NoError(t, Migrate(db, migrationSet("1", "2", "3"), "migrations"))
	set := migrationSet("1", "2")
	set["migrations/5_bad.up.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE t1 (id int);")} // t1 already exists
	set["migrations/5_bad.down.sql"] = &fstest.MapFile{Data: []byte("")}

	err := MigrateUpAllowAhead(db, set, "migrations")
	require.Error(t, err)
	var version int
	require.NoError(t, db.QueryRow(`SELECT version FROM schema_migrations`).Scan(&version))
	assert.Equal(t, 3, version)
}
