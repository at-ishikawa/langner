package database

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/schemas"
)

// Migration 045 creates answer_grades with its export and attempt indexes, and
// its down migration drops it again.
func TestAnswerGradesMigration_UpDown_LivePostgres_Integration(t *testing.T) {
	db := openDriftTestDB(t)
	tableExists := func() bool {
		var exists bool
		require.NoError(t, db.Get(&exists, `SELECT to_regclass('answer_grades') IS NOT NULL`))
		return exists
	}

	require.NoError(t, MigrateTo(db, schemas.Migrations, "migrations", 44))
	assert.False(t, tableExists())

	require.NoError(t, MigrateTo(db, schemas.Migrations, "migrations", 45))
	assert.True(t, tableExists())
	var indexes []string
	require.NoError(t, db.Select(&indexes, `SELECT indexname FROM pg_indexes WHERE tablename = 'answer_grades' ORDER BY indexname`))
	assert.Equal(t, []string{"answer_grades_pkey", "idx_answer_grades_learning_log", "idx_answer_grades_root_family_log", "idx_answer_grades_user_created"}, indexes)

	require.NoError(t, MigrateTo(db, schemas.Migrations, "migrations", 44))
	assert.False(t, tableExists())
	require.NoError(t, Migrate(db, schemas.Migrations, "migrations"))
	assert.True(t, tableExists())
}
