package database

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/schemas"
)

// Migration 048 adds notebook sources and licenses: two columns on
// content_indexes, a source column on content_note_examples and three new
// tables. Its down migration removes them again, and content stored before it
// keeps loading with empty defaults.
func TestNotebookSourcesMigration_UpDown_LivePostgres_Integration(t *testing.T) {
	db := openDriftTestDB(t)
	tableExists := func(table string) bool {
		var exists bool
		require.NoError(t, db.Get(&exists, `SELECT to_regclass($1) IS NOT NULL`, table))
		return exists
	}
	hasColumn := func(table, column string) bool {
		ok, err := columnExists(db, table, column)
		require.NoError(t, err)
		return ok
	}
	newTables := []string{"content_sources", "content_note_sources", "content_origin_sources"}

	require.NoError(t, MigrateTo(db, schemas.Migrations, "migrations", 47))
	for _, table := range newTables {
		assert.False(t, tableExists(table), table)
	}
	assert.False(t, hasColumn("content_indexes", "license"))
	// A notebook stored before 048.
	_, err := db.Exec(`INSERT INTO notebooks (notebook_id) VALUES ('nb-before-048');
		INSERT INTO content_indexes (notebook_id, family, kind, name) VALUES ('nb-before-048', 'flashcards', 'Flashcard', 'Before')`)
	require.NoError(t, err)

	require.NoError(t, MigrateTo(db, schemas.Migrations, "migrations", 48))
	for _, table := range newTables {
		assert.True(t, tableExists(table), table)
	}
	assert.True(t, hasColumn("content_indexes", "license"))
	assert.True(t, hasColumn("content_indexes", "license_url"))
	assert.True(t, hasColumn("content_note_examples", "source"))
	var license string
	require.NoError(t, db.Get(&license, `SELECT license FROM content_indexes WHERE notebook_id = 'nb-before-048'`))
	assert.Empty(t, license, "existing content gets an empty license")

	require.NoError(t, MigrateTo(db, schemas.Migrations, "migrations", 47))
	for _, table := range newTables {
		assert.False(t, tableExists(table), table)
	}
	assert.False(t, hasColumn("content_indexes", "license"))
	assert.False(t, hasColumn("content_note_examples", "source"))
	require.NoError(t, Migrate(db, schemas.Migrations, "migrations"))
	assert.True(t, tableExists("content_sources"))
}
