package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/testutil"
)

// These tests delete an account end to end, on the server's own construction
// from config.example.yml: the owner pushes the example open-words notebook,
// has learning history on its words, and deletes the account through DELETE
// /auth/account.

func deleteAccount(t *testing.T, f sourcesFixture, userID int64, username string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewAuthHandler(AuthHandlerConfig{Users: auth.NewUserRepository(f.db)})
	req := httptest.NewRequest(http.MethodDelete, "/auth/account", strings.NewReader(`{"username":"`+username+`"}`))
	req = req.WithContext(auth.WithSession(req.Context(), auth.Session{UserID: userID}))
	rec := httptest.NewRecorder()
	h.Account(rec, req)
	return rec
}

func usernameOf(t *testing.T, f sourcesFixture, userID int64) string {
	t.Helper()
	var name string
	require.NoError(t, f.db.Get(&name, `SELECT username FROM users WHERE id = $1`, userID))
	return name
}

func countRows(t *testing.T, f sourcesFixture, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.Get(&n, query, args...))
	return n
}

// logAnswer records one learning-history row of userID for noteID.
func logAnswer(t *testing.T, f sourcesFixture, userID, noteID int64) {
	t.Helper()
	_, err := f.db.Exec(`INSERT INTO learning_logs (user_id, note_id, status, learned_at, quality, response_time_ms, quiz_type, interval_days, source_notebook_id, concept_key)
		VALUES ($1, $2, 'understood', now(), 4, 1000, 'notebook', 6, '', '')`, userID, noteID)
	require.NoError(t, err)
}

func TestDeleteAccount_RefusesWhileAPublishedNotebookIsOwned_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	nbID := f.pushOpenWords(t, ctx, notebook.VisibilityPublic)

	rec := deleteAccount(t, f, f.ownerID, usernameOf(t, f, f.ownerID))

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "You still have notebooks published for everyone: Open Words (composite attribution demo).")
	assert.Contains(t, rec.Body.String(), "(Error ACC-102)")
	// Nothing is deleted.
	assert.Equal(t, 1, countRows(t, f, `SELECT count(*) FROM users WHERE id = $1`, f.ownerID))
	assert.Equal(t, 1, countRows(t, f, `SELECT count(*) FROM notebooks WHERE notebook_id = $1`, nbID))
}

func TestDeleteAccount_RefusesAWrongUsername_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)

	rec := deleteAccount(t, f, f.ownerID, "someone-else")

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "The username doesn't match. Type your username exactly as shown. (Error ACC-101)")
	assert.Equal(t, 1, countRows(t, f, `SELECT count(*) FROM users WHERE id = $1`, f.ownerID))
}

func TestDeleteAccount_DeletesTheUserTheirNotebooksAndTheirUnusedNotes_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	f.importCatalogNotebooks(t, "idioms")
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	nbID := f.pushOpenWords(t, ctx, notebook.VisibilityPrivate)

	var noteIDs []int64
	require.NoError(t, f.db.Select(&noteIDs, `SELECT note_id FROM notebook_notes WHERE notebook_id = $1 ORDER BY note_id`, nbID))
	require.GreaterOrEqual(t, len(noteIDs), 2, "open-words has several words")
	// The owner has history on every word; another learner has history on the
	// first one (so that note must stay).
	for _, id := range noteIDs {
		logAnswer(t, f, f.ownerID, id)
	}
	sharedNote := noteIDs[0]
	logAnswer(t, f, f.otherID, sharedNote)
	catalogNotes := countRows(t, f, `SELECT count(*) FROM notebook_notes WHERE notebook_id = 'idioms'`)
	// History keys earlier use leaves under the notebook's id (they have no
	// foreign key to notebooks): a grammar item the owner answered, with its
	// log, and an origin row.
	var correctionID int64
	require.NoError(t, f.db.Get(&correctionID,
		`INSERT INTO grammar_corrections (notebook_id, sense_id) VALUES ($1, 'c-1') RETURNING id`, nbID))
	_, err := f.db.Exec(`INSERT INTO learning_logs (user_id, correction_id, status, learned_at, quality, response_time_ms, quiz_type, interval_days, source_notebook_id, concept_key)
		VALUES ($1, $2, 'understood', now(), 4, 1000, 'grammar', 6, '', '')`, f.ownerID, correctionID)
	require.NoError(t, err)
	_, err = f.db.Exec(`INSERT INTO etymology_origins (notebook_id, session_title, origin, type, language, sense, meaning)
		VALUES ($1, 'Unit 1', 'lumen', 'root', 'Latin', '', 'light')`, nbID)
	require.NoError(t, err)

	rec := deleteAccount(t, f, f.ownerID, usernameOf(t, f, f.ownerID))

	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM users WHERE id = $1`, f.ownerID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notebooks WHERE notebook_id = $1`, nbID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM content_indexes WHERE notebook_id = $1`, nbID), "the notebook's content goes with it")
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notebook_notes WHERE notebook_id = $1`, nbID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM etymology_origins WHERE notebook_id = $1`, nbID), "the notebook's origins go with it")
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM grammar_corrections WHERE notebook_id = $1`, nbID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM learning_logs WHERE user_id = $1`, f.ownerID))
	// The note another learner studied stays, with that learner's history;
	// the owner's other notes are gone.
	assert.Equal(t, 1, countRows(t, f, `SELECT count(*) FROM notes WHERE id = $1`, sharedNote))
	assert.Equal(t, 1, countRows(t, f, `SELECT count(*) FROM learning_logs WHERE user_id = $1`, f.otherID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notes WHERE id = ANY($1)`, noteIDs[1:]))
	// Nobody else's data changes.
	assert.Equal(t, 1, countRows(t, f, `SELECT count(*) FROM users WHERE id = $1`, f.otherID))
	assert.Equal(t, catalogNotes, countRows(t, f, `SELECT count(*) FROM notebook_notes WHERE notebook_id = 'idioms'`))
}
