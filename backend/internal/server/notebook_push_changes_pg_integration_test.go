package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
	"github.com/at-ishikawa/langner/internal/testutil"
)

// These tests pin what `langner notebooks push` reports: CREATED / UPDATED /
// UNCHANGED, how an existing notebook was matched, and the per-kind change
// summary. They push the example composite bundle
// examples/user-notebooks/invented-roots (a definitions family + an etymology
// family with invented roots) through the server's NotebookHandler against a
// live Postgres (see newPushFixture). Postgres-only: they skip without
// LANGNER_INTEGRATION_DB_URL.

var inventedRootsFiles = []string{
	"definitions/index.yml", "definitions/definitions.yml",
	"etymology/index.yml", "etymology/origins.yml",
}

// inventedRootsBundle reads the example bundle as a composite push carries it,
// keyed by its family-prefixed path.
func inventedRootsBundle(t *testing.T) map[string]string {
	t.Helper()
	base := filepath.Join(repoRootForVisibilityTest(t), "examples", "user-notebooks", "invented-roots")
	files := make(map[string]string, len(inventedRootsFiles))
	for _, rel := range inventedRootsFiles {
		content, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(rel)))
		require.NoError(t, err)
		files[rel] = string(content)
	}
	return files
}

// editBundle returns a copy of files with old replaced by new in file rel.
func editBundle(t *testing.T, files map[string]string, rel, old, new string) map[string]string {
	t.Helper()
	require.Contains(t, files[rel], old)
	out := make(map[string]string, len(files))
	for k, v := range files {
		out[k] = v
	}
	out[rel] = strings.Replace(files[rel], old, new, 1)
	return out
}

func pushInventedRoots(t *testing.T, ctx context.Context, h *NotebookHandler, id string, files map[string]string) *apiv1.PushNotebookResponse {
	t.Helper()
	var protoFiles []*apiv1.NotebookFile
	for _, rel := range inventedRootsFiles {
		protoFiles = append(protoFiles, &apiv1.NotebookFile{Path: rel, Content: []byte(files[rel])})
	}
	resp, err := h.PushNotebook(ctx, connect.NewRequest(&apiv1.PushNotebookRequest{
		NotebookId: id,
		Kind:       compositeKind,
		Name:       "Invented Roots (push change summary demo)",
		Files:      protoFiles,
	}))
	require.NoError(t, err)
	return resp.Msg
}

// changesByKind indexes a response's changes by kind.
func changesByKind(resp *apiv1.PushNotebookResponse) map[string]*apiv1.PushChange {
	out := make(map[string]*apiv1.PushChange)
	for _, c := range resp.Changes {
		out[c.Kind] = c
	}
	return out
}

// contentWriteMarks returns the transaction id that last wrote the notebook's
// registry row and each of its content rows: a rewrite of either changes them.
func contentWriteMarks(t *testing.T, f pushFixture, nbID string) []string {
	t.Helper()
	var marks []string
	require.NoError(t, f.db.Select(&marks,
		`SELECT xmin::text FROM notebooks WHERE notebook_id = $1
		 UNION ALL SELECT xmin::text FROM content_indexes WHERE notebook_id = $1
		 UNION ALL SELECT xmin::text FROM content_origins WHERE notebook_id = $1
		 UNION ALL SELECT xmin::text FROM content_notes WHERE notebook_id = $1`, nbID))
	require.NotEmpty(t, marks)
	return marks
}

func TestPushNotebook_ReportsChanges_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	bundle := inventedRootsBundle(t)

	// Create: the declared id matches nothing the owner has, so a new id is
	// minted and every file and item is reported as added.
	created := pushInventedRoots(t, ctx, f.notebookHandler, "", bundle)
	nbID := created.NotebookId
	require.True(t, strings.HasPrefix(nbID, notebook.NotebookIDPrefix))
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_CREATED, created.Action)
	assert.Equal(t, apiv1.PushMatch_PUSH_MATCH_UNSPECIFIED, created.MatchedBy)
	assert.Equal(t, int32(2), created.ImportedRows["notes"], "both words get a note")
	got := changesByKind(created)
	assert.Len(t, got, 3, "files, definitions and origins")
	assert.Equal(t, &apiv1.PushChange{Kind: "files", Added: 4, AddedSamples: []string{
		"definitions/index.yml", "definitions/definitions.yml", "etymology/index.yml", "etymology/origins.yml",
	}}, got["files"])
	assert.Equal(t, &apiv1.PushChange{Kind: "definitions", Added: 2, AddedSamples: []string{"glorbid", "vexatory"}}, got["definitions"])
	assert.Equal(t, &apiv1.PushChange{Kind: "origins", Added: 3, AddedSamples: []string{"glorbare", "vexare", "trundare"}}, got["origins"])

	// A graded attempt, to prove learning history stays attached across updates.
	cards, err := f.svc.LoadCards(f.ownerID, []string{nbID}, true, nil)
	require.NoError(t, err)
	require.NotEmpty(t, cards)
	require.NoError(t, f.svc.SaveResult(context.Background(), f.ownerID, cards[0], quiz.GradeResult{Correct: true, Quality: 5}, 1200))

	// Unchanged: identical bytes with --id write no content rows, but the
	// notes are still ensured (a note removed meanwhile comes back).
	marks := contentWriteMarks(t, f, nbID)
	_, err = f.db.Exec(`DELETE FROM notebook_notes WHERE notebook_id = $1`, nbID)
	require.NoError(t, err)
	unchanged := pushInventedRoots(t, ctx, f.notebookHandler, nbID, bundle)
	assert.Equal(t, nbID, unchanged.NotebookId)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UNCHANGED, unchanged.Action)
	assert.Equal(t, apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID, unchanged.MatchedBy)
	assert.Empty(t, unchanged.Changes)
	assert.Equal(t, marks, contentWriteMarks(t, f, nbID), "an unchanged push rewrites no rows")
	var links int
	require.NoError(t, f.db.Get(&links, `SELECT COUNT(*) FROM notebook_notes WHERE notebook_id = $1`, nbID))
	assert.Equal(t, 2, links, "an unchanged push still ensures the notebook's notes")

	// Updated: one origin's note changes.
	bundle = editBundle(t, bundle, "etymology/origins.yml",
		`note: "Look for glorb in English words."`, `note: "Look for glorb and glorp in English words."`)
	updated := pushInventedRoots(t, ctx, f.notebookHandler, nbID, bundle)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, updated.Action)
	assert.Equal(t, apiv1.PushMatch_PUSH_MATCH_EXPLICIT_ID, updated.MatchedBy)
	assert.Equal(t, []*apiv1.PushChange{
		{Kind: "files", Changed: 1, ChangedSamples: []string{"etymology/origins.yml"}},
		{Kind: "origins", Changed: 1, ChangedSamples: []string{"glorbare"}},
	}, updated.Changes)
	var note string
	require.NoError(t, f.db.Get(&note, `SELECT note FROM content_origins WHERE notebook_id = $1 AND origin = 'glorbare'`, nbID))
	assert.Equal(t, "Look for glorb and glorp in English words.", note, "the edit is stored")

	// Updated: an origin is added and another removed.
	bundle = editBundle(t, bundle, "etymology/origins.yml", `        - origin: trundare
          type: root
          language: Latin
          meaning: "to roll along"
          english_forms: [trund]
`, `        - origin: plumere
          type: root
          language: Latin
          meaning: "to float"
`)
	swapped := pushInventedRoots(t, ctx, f.notebookHandler, nbID, bundle)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, swapped.Action)
	assert.Equal(t, &apiv1.PushChange{
		Kind: "origins", Added: 1, Removed: 1, AddedSamples: []string{"plumere"}, RemovedSamples: []string{"trundare"},
	}, changesByKind(swapped)["origins"])

	// Updated: a definition's example only — no new vocabulary note.
	bundle = editBundle(t, bundle, "definitions/definitions.yml",
		"The glorbid lamp barely lit the hall.", "The glorbid lamp barely lit the room.")
	example := pushInventedRoots(t, ctx, f.notebookHandler, nbID, bundle)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, example.Action)
	assert.Equal(t, []*apiv1.PushChange{
		{Kind: "files", Changed: 1, ChangedSamples: []string{"definitions/definitions.yml"}},
		{Kind: "definitions", Changed: 1, ChangedSamples: []string{"glorbid"}},
	}, example.Changes)
	assert.Equal(t, int32(0), example.ImportedRows["notes"], "an edited word needs no new note")

	// Learning history stays attached (L3): the attempt is still linked to the
	// notebook's notes after every update.
	var logs int
	require.NoError(t, f.db.Get(&logs,
		`SELECT COUNT(*) FROM learning_logs l JOIN notebook_notes nn ON nn.note_id = l.note_id
		 WHERE nn.notebook_id = $1 AND l.user_id = $2`, nbID, f.ownerID))
	assert.Equal(t, 1, logs)

	// Display-name match: no --id, and the declared id is not a notebook, so
	// the owner's only notebook with this name is updated.
	byName := pushInventedRoots(t, ctx, f.notebookHandler, "", bundle)
	assert.Equal(t, nbID, byName.NotebookId)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UNCHANGED, byName.Action)
	assert.Equal(t, apiv1.PushMatch_PUSH_MATCH_DISPLAY_NAME, byName.MatchedBy)
}

// A bundle whose declared id is a notebook the caller owns (a claimed shipped
// notebook) is matched by its declared id, keeps its source and visibility,
// and a re-push of the same bytes is UNCHANGED.
func TestPushNotebook_ReportsDeclaredIDMatch_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	require.NoError(t, dbseed.SetNotebookOwner(context.Background(), f.db, "invented-roots", &f.ownerID, "private", "shipped"))
	bundle := inventedRootsBundle(t)

	first := pushInventedRoots(t, ctx, f.notebookHandler, "", bundle)
	assert.Equal(t, "invented-roots", first.NotebookId)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, first.Action)
	assert.Equal(t, apiv1.PushMatch_PUSH_MATCH_DECLARED_ID, first.MatchedBy)
	assert.Equal(t, int32(3), changesByKind(first)["origins"].Added, "the claimed notebook had no content yet")

	second := pushInventedRoots(t, ctx, f.notebookHandler, "", bundle)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UNCHANGED, second.Action)
	assert.Equal(t, apiv1.PushMatch_PUSH_MATCH_DECLARED_ID, second.MatchedBy)

	var source, visibility string
	require.NoError(t, f.db.QueryRow(`SELECT source, visibility FROM notebooks WHERE notebook_id = 'invented-roots'`).Scan(&source, &visibility))
	assert.Equal(t, "shipped", source)
	assert.Equal(t, notebook.VisibilityPrivate, visibility)
}
