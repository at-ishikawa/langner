package serverapp_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/clicmd"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/internal/serverapp"
	"github.com/at-ishikawa/langner/schemas"
)

// TestNotebooksPush_CLIReport_LivePostgres_Integration runs `langner notebooks
// push` against the real server (BuildHandler from config.example.yml, with
// auth) and checks what it prints when it creates a notebook, re-pushes the
// same bundle, and pushes an edited origin note. The bundle is the example
// composite notebook examples/user-notebooks/invented-roots.
func TestNotebooksPush_CLIReport_LivePostgres_Integration(t *testing.T) {
	dsn := os.Getenv("LANGNER_INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("LANGNER_INTEGRATION_DB_URL not set")
	}
	root := findRepoRoot(t)
	oldWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(root))
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	db, err := sqlx.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))

	loader, err := config.NewConfigLoader("config.example.yml")
	require.NoError(t, err)
	cfg, err := loader.Load()
	require.NoError(t, err)
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	password, _ := u.User.Password()
	cfg.Database = config.DatabaseConfig{Host: u.Hostname(), Port: port, Database: strings.TrimPrefix(u.Path, "/"), Username: u.User.Username(), Password: password}
	cfg.Auth.TokenSigningKey = "push-cli-test-signing-key"
	cfg.Inference.Mode = "mock"

	token, err := clicmd.IssueTestToken(context.Background(), cfg, db, "push-cli@example.com")
	require.NoError(t, err)
	handler, _, cleanup, err := serverapp.BuildHandler(cfg)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LANGNER_SERVER", srv.URL)
	t.Setenv("LANGNER_TOKEN", token)

	// Work on a copy so the bundle can be edited.
	bundle := t.TempDir()
	src := filepath.Join(root, "examples", "user-notebooks", "invented-roots")
	for _, rel := range []string{"definitions/index.yml", "definitions/definitions.yml", "etymology/index.yml", "etymology/origins.yml"} {
		data, err := os.ReadFile(filepath.Join(src, rel))
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(bundle, rel)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(bundle, rel), data, 0o644))
	}
	push := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := clicmd.NewNotebooksCommand()
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"push", bundle}, args...))
		require.NoError(t, cmd.Execute())
		return out.String()
	}

	created := push()
	var nbID string
	require.NoError(t, db.Get(&nbID, `SELECT notebook_id FROM notebooks`))
	assert.Equal(t, "Created notebook "+nbID+" (new)\n"+
		"  files: 4 added · definitions: 2 added · origins: 3 added\n"+
		"  new vocabulary notes: 2\n", created)

	assert.Equal(t, "Unchanged: "+nbID+" already matches this bundle (nothing written)\n", push())

	origins := filepath.Join(bundle, "etymology", "origins.yml")
	data, err := os.ReadFile(origins)
	require.NoError(t, err)
	edited := strings.Replace(string(data), "Look for glorb in English words.", "Look for glorb and glorp in English words.", 1)
	require.NotEqual(t, string(data), edited)
	require.NoError(t, os.WriteFile(origins, []byte(edited), 0o644))
	assert.Equal(t, "Updated notebook "+nbID+" (matched by --id)\n"+
		"  files:   1 changed\n"+
		"  origins: 1 changed (glorbare), 0 added, 0 removed\n"+
		"  new vocabulary notes: 0\n", push("--id", nbID))
}
