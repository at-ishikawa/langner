package server

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/datasync"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
	"github.com/at-ishikawa/langner/internal/testutil"
)

// These tests pin push's safety checks against a live Postgres, through the
// server's NotebookHandler (see newPushFixture): a push that would drop
// families of a composite notebook is refused, a bundle declaring another
// notebook of the caller's is refused when pushed into --id, and a push keeps
// the notebook's word links in step with its content. The fixtures are
// invented composite notebooks (course-a, course-b, my-course) with a
// definitions family and an etymology family. Postgres-only: they skip
// without LANGNER_INTEGRATION_DB_URL.

// courseWord is one definitions word of an invented course notebook.
type courseWord struct {
	expression, senseID, origin string
}

var (
	courseAWords = []courseWord{
		{"glorbid", "glorbid-course-a", "glorbare"},
		{"glorbent", "", "glorbare"},
		{"vexatory", "", "vexare"},
	}
	courseBWords = []courseWord{
		{"plumic", "plumic-course-b", "plumere"},
		{"plumescent", "", "plumere"},
		{"trundle", "", "trundare"},
	}
)

// courseBundle renders a composite notebook bundle (definitions/ + etymology/,
// both declaring id) keyed by its family-prefixed path, in the on-disk format
// `langner notebooks push` uploads.
func courseBundle(id, name string, words []courseWord) map[string]string {
	var defs, origins strings.Builder
	defs.WriteString("- metadata:\n    title: \"UNIT ONE\"\n  scenes:\n    - metadata:\n        index: 0\n        title: \"words\"\n      expressions:\n")
	seen := map[string]bool{}
	for _, w := range words {
		fmt.Fprintf(&defs, "        - expression: %s\n", w.expression)
		if w.senseID != "" {
			fmt.Fprintf(&defs, "          id: %s\n", w.senseID)
		}
		fmt.Fprintf(&defs, "          meaning: \"meaning of %s\"\n", w.expression)
		fmt.Fprintf(&defs, "          origin_parts:\n            - { origin: %s, language: Latin }\n", w.origin)
		if !seen[w.origin] {
			seen[w.origin] = true
			fmt.Fprintf(&origins, "        - origin: %s\n          type: root\n          language: Latin\n          meaning: \"root %s\"\n", w.origin, w.origin)
		}
	}
	return map[string]string{
		"definitions/index.yml": fmt.Sprintf("id: %s\nname: %q\nnotebooks:\n  - ./unit1.yml\n", id, name),
		"definitions/unit1.yml": defs.String(),
		"etymology/index.yml":   fmt.Sprintf("id: %s\nkind: Etymology\nname: %q\nnotebooks:\n  - ./origins.yml\n", id, name),
		"etymology/origins.yml": "- event: \"UNIT ONE\"\n  scenes:\n    - scene: \"words\"\n      origins:\n" + origins.String(),
	}
}

// pushBundle pushes files through the handler. A composite bundle sends its
// family-prefixed paths; a single-family bundle (paths without a family
// folder) sends kind.
func pushBundle(ctx context.Context, h *NotebookHandler, files map[string]string, req *apiv1.PushNotebookRequest) (*apiv1.PushNotebookResponse, error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		req.Files = append(req.Files, &apiv1.NotebookFile{Path: p, Content: []byte(files[p])})
	}
	if req.Kind == "" {
		req.Kind = compositeKind
	}
	resp, err := h.PushNotebook(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// mustPush pushes files and fails the test on an error.
func mustPush(t *testing.T, ctx context.Context, h *NotebookHandler, files map[string]string, req *apiv1.PushNotebookRequest) *apiv1.PushNotebookResponse {
	t.Helper()
	resp, err := pushBundle(ctx, h, files, req)
	require.NoError(t, err)
	return resp
}

// requirePushRefused asserts err is a push refusal with the given connect
// code and error code.
func requirePushRefused(t *testing.T, err error, status connect.Code, code apperr.Code) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, status, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "(Error "+string(code)+")")
}

// linkedWords returns the words linked to a notebook, sorted.
func linkedWords(t *testing.T, f pushFixture, nbID string) []string {
	t.Helper()
	var words []string
	require.NoError(t, f.db.Select(&words,
		`SELECT n."usage" FROM notebook_notes nn JOIN notes n ON n.id = nn.note_id
		 WHERE nn.notebook_id = $1 ORDER BY n."usage"`, nbID))
	return words
}

// expressions returns the sorted expressions of words.
func expressions(words []courseWord) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		out = append(out, w.expression)
	}
	sort.Strings(out)
	return out
}

// logsOf counts the learning logs of a word, whatever notebook it was
// answered in.
func logsOf(t *testing.T, f pushFixture, word string) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.Get(&n,
		`SELECT COUNT(*) FROM learning_logs l JOIN notes n ON n.id = l.note_id WHERE n."usage" = $1`, word))
	return n
}

// noteExists reports whether a word still has its notes row.
func noteExists(t *testing.T, f pushFixture, word string) bool {
	t.Helper()
	var n int
	require.NoError(t, f.db.Get(&n, `SELECT COUNT(*) FROM notes WHERE "usage" = $1`, word))
	return n > 0
}

// answerAll records a correct attempt for every card of a notebook.
func answerAll(t *testing.T, f pushFixture, nbID string) {
	t.Helper()
	cards, err := f.svc.LoadCards(f.ownerID, []string{nbID}, true, nil)
	require.NoError(t, err)
	require.NotEmpty(t, cards)
	for _, c := range cards {
		require.NoError(t, f.svc.SaveResult(context.Background(), f.ownerID, c, quiz.GradeResult{Correct: true, Quality: 5}, 1000))
	}
}

// ownedCourse registers an empty notebook row with the given id owned by the
// fixture's owner and pushes the course bundle into it (matched by its
// declared id).
func ownedCourse(t *testing.T, ctx context.Context, f pushFixture, id, name string, words []courseWord) map[string]string {
	t.Helper()
	require.NoError(t, dbseed.SetNotebookOwner(context.Background(), f.db, id, &f.ownerID, notebook.VisibilityPrivate, "user"))
	bundle := courseBundle(id, name, words)
	resp := mustPush(t, ctx, f.notebookHandler, bundle, &apiv1.PushNotebookRequest{})
	require.Equal(t, id, resp.NotebookId)
	return bundle
}

// familyFiles returns one family of a composite bundle as a single-family
// bundle (paths without the family folder).
func familyFiles(bundle map[string]string, family string) map[string]string {
	out := map[string]string{}
	for p, c := range bundle {
		if rest, ok := strings.CutPrefix(p, family+"/"); ok {
			out[rest] = c
		}
	}
	return out
}

func TestPushNotebook_RefusesDroppingFamilies_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	bundle := ownedCourse(t, ctx, f, "course-a", "Course A", courseAWords)
	answerAll(t, f, "course-a")

	// Only the etymology family, pushed into the composite notebook: refused,
	// and nothing is written.
	marks := contentWriteMarks(t, f, "course-a")
	_, err := pushBundle(ctx, f.notebookHandler, familyFiles(bundle, "etymology"),
		&apiv1.PushNotebookRequest{NotebookId: "course-a", Kind: "Etymology"})
	requirePushRefused(t, err, connect.CodeFailedPrecondition, apperr.PushFamiliesMissing)
	assert.Contains(t, err.Error(), `Notebook "course-a" also has the definitions family`)
	assert.Contains(t, err.Error(), "(definitions/, etymology/)")
	assert.Contains(t, err.Error(), "--replace-families")
	assert.Equal(t, marks, contentWriteMarks(t, f, "course-a"), "a refused push writes nothing")
	var defNotes int
	require.NoError(t, f.db.Get(&defNotes, `SELECT COUNT(*) FROM content_notes WHERE notebook_id = 'course-a' AND family = 'definitions'`))
	assert.Equal(t, 3, defNotes, "the definitions family is intact")
	assert.Equal(t, expressions(courseAWords), linkedWords(t, f, "course-a"))

	// The same push with --replace-families drops the family and says so.
	replaced := mustPush(t, ctx, f.notebookHandler, familyFiles(bundle, "etymology"),
		&apiv1.PushNotebookRequest{NotebookId: "course-a", Kind: "Etymology", ReplaceFamilies: true})
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, replaced.Action)
	got := changesByKind(replaced)
	assert.Equal(t, "families", replaced.Changes[0].Kind, "the dropped family leads the summary")
	assert.Equal(t, &apiv1.PushChange{Kind: "families", Removed: 1, RemovedSamples: []string{"definitions"}}, got["families"])
	assert.Equal(t, int32(3), got["definitions"].Removed)
	assert.Equal(t, &apiv1.PushChange{Kind: "links", Removed: 3, RemovedSamples: []string{"glorbid", "glorbent", "vexatory"}}, got["links"])
	var families []string
	require.NoError(t, f.db.Select(&families, `SELECT family FROM content_indexes WHERE notebook_id = 'course-a'`))
	assert.Equal(t, []string{"etymology"}, families)
	assert.Empty(t, linkedWords(t, f, "course-a"))
	for _, w := range courseAWords {
		assert.True(t, noteExists(t, f, w.expression), "%s keeps its note", w.expression)
		assert.Equal(t, 1, logsOf(t, f, w.expression), "%s keeps its learning log", w.expression)
	}

	// A composite push with both families replaces both, as before.
	both := mustPush(t, ctx, f.notebookHandler, bundle, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, both.Action)
	assert.NotContains(t, changesByKind(both), "families")
	families = nil
	require.NoError(t, f.db.Select(&families, `SELECT family FROM content_indexes WHERE notebook_id = 'course-a' ORDER BY family`))
	assert.Equal(t, []string{"definitions", "etymology"}, families)
	assert.Equal(t, expressions(courseAWords), linkedWords(t, f, "course-a"))
}

func TestPushNotebook_DeclaredIDOfAnotherNotebook_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	bundleA := ownedCourse(t, ctx, f, "course-a", "Course A", courseAWords)
	bundleB := ownedCourse(t, ctx, f, "course-b", "Course B", courseBWords)
	answerAll(t, f, "course-a")
	answerAll(t, f, "course-b")

	// course-b's folder pushed into course-a: refused, nothing written.
	marks := contentWriteMarks(t, f, "course-a")
	_, err := pushBundle(ctx, f.notebookHandler, bundleB, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
	requirePushRefused(t, err, connect.CodeFailedPrecondition, apperr.PushDeclaredIDMismatch)
	assert.Contains(t, err.Error(), `The bundle declares id "course-b", which is your notebook "Course B"; refusing to push it into "course-a". Pass --id course-b, or --force-id to overwrite anyway.`)
	assert.Equal(t, marks, contentWriteMarks(t, f, "course-a"))
	assert.Equal(t, expressions(courseAWords), linkedWords(t, f, "course-a"))

	// With --force-id it is stored, and the summary says which check applied
	// and that course-a's words left it.
	forced := mustPush(t, ctx, f.notebookHandler, bundleB, &apiv1.PushNotebookRequest{NotebookId: "course-a", ForceId: true})
	assert.Equal(t, "course-a", forced.NotebookId)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, forced.Action)
	assert.Equal(t, []string{
		`--force-id: pushed into "course-a" although the bundle declares your notebook "course-b" ("Course B")`,
		`display name "Course B" replaces the stored name "Course A"`,
	}, forced.Notices)
	assert.Equal(t, &apiv1.PushChange{Kind: "links", Removed: 3, RemovedSamples: []string{"glorbid", "glorbent", "vexatory"}},
		changesByKind(forced)["links"])
	assert.Equal(t, expressions(courseBWords), linkedWords(t, f, "course-a"))

	// Pushing the right folder restores course-a: its content and links are
	// exactly its own again; course-b is untouched; every word keeps its log.
	restored := mustPush(t, ctx, f.notebookHandler, bundleA, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, restored.Action)
	assert.Equal(t, []string{`display name "Course A" replaces the stored name "Course B"`}, restored.Notices,
		"the declared id matches --id, so only the name is noted")
	assert.Equal(t, expressions(courseAWords), linkedWords(t, f, "course-a"))
	assert.Equal(t, expressions(courseBWords), linkedWords(t, f, "course-b"))
	var name string
	require.NoError(t, f.db.Get(&name, `SELECT name FROM content_indexes WHERE notebook_id = 'course-a' AND family = 'definitions'`))
	assert.Equal(t, "Course A", name)
	for _, w := range append(append([]courseWord{}, courseAWords...), courseBWords...) {
		assert.Equal(t, 1, logsOf(t, f, w.expression), "%s keeps its learning log", w.expression)
	}
}

// The incident's leftover state: before push synced links, pushing course-b
// into course-a added course-b's word links to course-a (content import only
// adds), and re-pushing course-a never removed them. The next push of
// course-a repairs it, even when its bundle is already stored (UNCHANGED),
// without rewriting the content.
func TestPushNotebook_RepairsStaleLinks_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	// course-b has more words than course-a has links, as in the incident:
	// content import skips a notebook that already has as many links as its
	// content has words, so a smaller bundle would have added none.
	wordsB := append(append([]courseWord{}, courseBWords...), courseWord{"trundlesome", "", "trundare"})
	bundleA := ownedCourse(t, ctx, f, "course-a", "Course A", courseAWords)
	ownedCourse(t, ctx, f, "course-b", "Course B", wordsB)
	answerAll(t, f, "course-a")
	answerAll(t, f, "course-b")

	// Seed the stale links through the write path that made them: content
	// import of course-b's words under course-a's id.
	var files []notebook.NotebookFile
	for p, c := range courseBundle("course-a", "Course B", wordsB) {
		family, rest, _ := strings.Cut(p, "/")
		files = append(files, notebook.NotebookFile{Family: family, Path: rest, Content: []byte(c)})
	}
	asA, err := notebook.ParseBundle("course-a", files)
	require.NoError(t, err)
	_, err = datasync.EnsureContentNotes(context.Background(), f.db, asA)
	require.NoError(t, err)
	assert.Equal(t, sortedCopy(append(expressions(courseAWords), expressions(wordsB)...)), linkedWords(t, f, "course-a"))

	marks := contentWriteMarks(t, f, "course-a")
	resp := mustPush(t, ctx, f.notebookHandler, bundleA, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UNCHANGED, resp.Action)
	assert.Equal(t, []*apiv1.PushChange{{Kind: "links", Removed: 4, RemovedSamples: []string{"plumic", "plumescent", "trundle", "trundlesome"}}}, resp.Changes)
	assert.Equal(t, marks, contentWriteMarks(t, f, "course-a"), "an unchanged push rewrites no content")
	assert.Equal(t, expressions(courseAWords), linkedWords(t, f, "course-a"))
	assert.Equal(t, expressions(wordsB), linkedWords(t, f, "course-b"))
	for _, w := range append(append([]courseWord{}, courseAWords...), wordsB...) {
		assert.True(t, noteExists(t, f, w.expression))
		assert.Equal(t, 1, logsOf(t, f, w.expression), "%s keeps its learning log", w.expression)
	}

	// Once repaired, the same push removes nothing.
	again := mustPush(t, ctx, f.notebookHandler, bundleA, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UNCHANGED, again.Action)
	assert.Empty(t, again.Changes)
}

// A notebook whose id was minted at first push keeps declaring its folder's
// id; pushing it with --id is the normal case and is allowed.
func TestPushNotebook_MintedIDWithDeclaredID_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	bundle := courseBundle("my-course", "My Course", courseAWords)

	created := mustPush(t, ctx, f.notebookHandler, bundle, &apiv1.PushNotebookRequest{})
	require.Equal(t, apiv1.PushAction_PUSH_ACTION_CREATED, created.Action)
	nbID := created.NotebookId
	require.True(t, strings.HasPrefix(nbID, notebook.NotebookIDPrefix))

	edited := courseBundle("my-course", "My Course", courseAWords[:2])
	resp := mustPush(t, ctx, f.notebookHandler, edited, &apiv1.PushNotebookRequest{NotebookId: nbID})
	assert.Equal(t, nbID, resp.NotebookId)
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, resp.Action)
	assert.Equal(t, []string{
		fmt.Sprintf(`the bundle declares id "my-course", which is not one of your notebooks; pushed into %q`, nbID),
	}, resp.Notices)
	assert.Equal(t, &apiv1.PushChange{Kind: "links", Removed: 1, RemovedSamples: []string{"vexatory"}}, changesByKind(resp)["links"])
}

// A push that drops a word removes only that word's link; a word a learner
// saved from the reader is linked another way and stays.
func TestPushNotebook_RemovesOnlyImportLinks_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	f.notebookHandler.SetBookDeps(notebook.NewUserDefinitionsRepository(f.db), nil)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	ownedCourse(t, ctx, f, "course-a", "Course A", courseAWords)
	answerAll(t, f, "course-a")

	_, err := f.notebookHandler.RegisterDefinition(ctx, connect.NewRequest(&apiv1.RegisterDefinitionRequest{
		NotebookId:   "course-a",
		NotebookFile: "UNIT ONE",
		Expression:   "flonkish",
		Meaning:      "a saved word",
		PartOfSpeech: "adjective",
	}))
	require.NoError(t, err)
	assert.Contains(t, linkedWords(t, f, "course-a"), "flonkish")

	withoutGlorbent := courseBundle("course-a", "Course A", []courseWord{courseAWords[0], courseAWords[2]})
	resp := mustPush(t, ctx, f.notebookHandler, withoutGlorbent, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
	assert.Equal(t, apiv1.PushAction_PUSH_ACTION_UPDATED, resp.Action)
	got := changesByKind(resp)
	assert.Equal(t, &apiv1.PushChange{Kind: "definitions", Removed: 1, RemovedSamples: []string{"glorbent"}}, got["definitions"])
	assert.Equal(t, &apiv1.PushChange{Kind: "links", Removed: 1, RemovedSamples: []string{"glorbent"}}, got["links"])
	assert.Equal(t, []string{"flonkish", "glorbid", "vexatory"}, linkedWords(t, f, "course-a"))
	assert.True(t, noteExists(t, f, "glorbent"), "the dropped word keeps its note")
	assert.Equal(t, 1, logsOf(t, f, "glorbent"), "the dropped word keeps its learning log")
}

// Each failure while comparing or storing a push returns its own error code,
// and a failed store leaves the notebook as it was.
func TestPushNotebook_FailureCodes_LivePostgres_Integration(t *testing.T) {
	f := newPushFixture(t)
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	bundle := ownedCourse(t, ctx, f, "course-a", "Course A", courseAWords)
	edited := courseBundle("course-a", "Course A", courseAWords[:2])

	// breakTable renames a table for the length of fn, so a query that
	// reads it fails.
	breakTable := func(table string, fn func()) {
		t.Helper()
		_, err := f.db.Exec(fmt.Sprintf(`ALTER TABLE %s RENAME TO %s_unavailable`, table, table))
		require.NoError(t, err)
		defer func() {
			_, err := f.db.Exec(fmt.Sprintf(`ALTER TABLE %s_unavailable RENAME TO %s`, table, table))
			require.NoError(t, err)
		}()
		fn()
	}

	breakTable("content_indexes", func() {
		_, err := pushBundle(ctx, f.notebookHandler, bundle, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
		requirePushRefused(t, err, connect.CodeInternal, apperr.PushContentCheckFailed)
		assert.Contains(t, err.Error(), "Couldn't compare the notebook with the version on the server; nothing was changed.")
	})

	breakTable("content_origins", func() {
		_, err := pushBundle(ctx, f.notebookHandler, edited, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
		requirePushRefused(t, err, connect.CodeInternal, apperr.PushCompareFailed)
	})

	marks := contentWriteMarks(t, f, "course-a")
	breakTable("user_notebook_definitions", func() {
		_, err := pushBundle(ctx, f.notebookHandler, edited, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
		requirePushRefused(t, err, connect.CodeInternal, apperr.PushStoreFailed)
		assert.Contains(t, err.Error(), "Couldn't store the notebook; nothing was changed.")

		_, err = pushBundle(ctx, f.notebookHandler, bundle, &apiv1.PushNotebookRequest{NotebookId: "course-a"})
		requirePushRefused(t, err, connect.CodeInternal, apperr.PushStoreFailed)
	})
	assert.Equal(t, marks, contentWriteMarks(t, f, "course-a"), "the content replace rolled back with the failed link sync")
	assert.Equal(t, expressions(courseAWords), linkedWords(t, f, "course-a"))
}

// sortedCopy returns words sorted.
func sortedCopy(words []string) []string {
	out := append([]string{}, words...)
	sort.Strings(out)
	return out
}
