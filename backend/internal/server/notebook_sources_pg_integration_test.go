package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/bootstrap"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/internal/datasync"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
	"github.com/at-ishikawa/langner/internal/testutil"
	"github.com/at-ishikawa/langner/schemas"
)

// These tests drive notebook sources and licenses end to end through the
// server's own construction, built from config.example.yml: the example
// notebooks under examples/ (the composite open-words notebook and the
// single-family sourced-idioms / sourced-words / sourced-roots notebooks) are
// pushed or imported into Postgres, loaded back by the content Reader, and
// read through the notebook and quiz RPCs (see
// .claude/rules/verify-data-features-with-example-notebooks.md).

type sourcesFixture struct {
	db              *sqlx.DB
	cfg             *config.Config
	svc             *quiz.Service
	notebookHandler *NotebookHandler
	quizHandler     *QuizHandler
	ownerID         int64
	otherID         int64
}

func newSourcesFixture(t *testing.T) sourcesFixture {
	t.Helper()
	dsn := os.Getenv(integrationDBEnv)
	if dsn == "" {
		t.Skipf("%s not set; skipping live-Postgres notebook sources coverage", integrationDBEnv)
	}
	root := repoRootForVisibilityTest(t)
	oldWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(root)) // config.example.yml's dirs are repo-relative
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	db, err := sqlx.Open("pgx", database.WithServerQueryMode(dsn))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))

	loader, err := config.NewConfigLoader("config.example.yml")
	require.NoError(t, err)
	cfg, err := loader.Load()
	require.NoError(t, err)
	nbCfg := cfg.Notebooks
	nbCfg.LearningNotesDirectory = t.TempDir()

	ctx := context.Background()
	ownerID, err := dbseed.SeedUser(ctx, db, "sources-owner", "")
	require.NoError(t, err)
	otherID, err := dbseed.SeedUser(ctx, db, "sources-other", "")
	require.NoError(t, err)

	repos := bootstrap.BuildStateRepositories(nbCfg, cfg.Quiz, db)
	svc := quiz.NewService(nbCfg, inference.StaticResolver(mock.NewClient()), make(map[string]rapidapi.Response), repos.Learning, cfg.Quiz)
	svc.SetHistoryStore(repos.HistoryStore)
	svc.SetSkipStores(repos.SkipFlags, repos.Note, repos.Origin)
	svc.SetNotebookACL(repos.ACL)
	content := notebook.NewContentRepository(db)
	svc.SetContent(content, nil)

	h := NewNotebookHandler(nbCfg, config.TemplatesConfig{}, nil, inference.StaticResolver(mock.NewClient()), repos.Note)
	h.SetHistoryStore(repos.HistoryStore)
	h.SetNotebookACL(repos.ACL)
	h.SetContent(content, nil)
	h.SetPushDeps(db, notebook.NewNotebookStore(db))

	return sourcesFixture{db: db, cfg: cfg, svc: svc, notebookHandler: h, quizHandler: NewQuizHandler(svc), ownerID: ownerID, otherID: otherID}
}

// importCatalogNotebooks stores the given catalog notebooks the way
// `langner-admin migrate import-content` does: parsed from the configured
// directories and stored under their own id, with their notes.
func (f sourcesFixture) importCatalogNotebooks(t *testing.T, ids ...string) {
	t.Helper()
	ctx := context.Background()
	bundles, err := notebook.CollectBundles(notebook.ContentDirs{
		Stories: f.cfg.Notebooks.StoriesDirectories, Flashcards: f.cfg.Notebooks.FlashcardsDirectories,
		Books: f.cfg.Notebooks.BooksDirectories, Definitions: f.cfg.Notebooks.DefinitionsDirectories,
		Etymology: f.cfg.Notebooks.EtymologyDirectories, Journals: f.cfg.Notebooks.JournalsDirectories,
		Grammars: f.cfg.Notebooks.GrammarsDirectories,
	})
	require.NoError(t, err)
	store := notebook.NewNotebookStore(f.db)
	found := 0
	for _, b := range bundles {
		if !containsID(ids, b.ID) {
			continue
		}
		found++
		nc, err := notebook.ParseBundle(b.ID, b.Files)
		require.NoError(t, err, b.ID)
		require.NoError(t, store.ImportShippedBundle(ctx, "catalog", b.Name, notebook.HashBundle(b.Files), notebook.BundleBytes(b.Files), nc))
		_, err = datasync.EnsureContentNotes(ctx, f.db, nc)
		require.NoError(t, err)
	}
	require.Equal(t, len(ids), found, "every requested catalog notebook exists under examples/")
}

func containsID(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// openWordsBundle reads the composite open-words catalog notebook as a
// composite push carries it: each family's files under a family-prefixed path.
func openWordsBundle(t *testing.T) []*apiv1.NotebookFile {
	t.Helper()
	var files []*apiv1.NotebookFile
	for _, family := range []string{"flashcards", "definitions", "etymology"} {
		dir := filepath.Join("examples", family, "open-words")
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			content, err := os.ReadFile(filepath.Join(dir, e.Name()))
			require.NoError(t, err)
			files = append(files, &apiv1.NotebookFile{Path: family + "/" + e.Name(), Content: content})
		}
	}
	return files
}

func (f sourcesFixture) pushOpenWords(t *testing.T, ctx context.Context, visibility string) string {
	t.Helper()
	resp, err := f.notebookHandler.PushNotebook(ctx, connect.NewRequest(&apiv1.PushNotebookRequest{
		Kind: "composite", Name: "Open Words", Files: openWordsBundle(t), Visibility: visibility,
	}))
	require.NoError(t, err)
	return resp.Msg.NotebookId
}

func findWord(t *testing.T, resp *apiv1.GetNotebookDetailResponse, expression string) *apiv1.NotebookWord {
	t.Helper()
	for _, story := range resp.Stories {
		for _, scene := range story.Scenes {
			for _, w := range scene.Definitions {
				if w.Expression == expression {
					return w
				}
			}
		}
	}
	require.Failf(t, "word not found", "%q is not in notebook %s", expression, resp.NotebookId)
	return nil
}

func sourceNames(sources []*apiv1.NotebookSource) []string {
	var out []string
	for _, s := range sources {
		out = append(out, s.Name)
	}
	return out
}

// A composite notebook with flashcards/, definitions/ and etymology/, each with
// its own sources, pushes as one notebook; the license, sources, example
// sources and field sources survive push → DB → load and pull; every family's
// refs resolve against its own sources only; the reverse quiz never carries a
// ref or link.
func TestNotebookSources_CompositePushToLoad_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ctx := context.Background()
	ownerCtx := testutil.WithTestUser(ctx, f.ownerID)
	nbID := f.pushOpenWords(t, ownerCtx, "")

	// --- Stored in the content tables ---
	var licenses []string
	require.NoError(t, f.db.Select(&licenses, `SELECT family || '=' || license FROM content_indexes WHERE notebook_id = $1 ORDER BY family`, nbID))
	assert.Equal(t, []string{"definitions=CC BY-SA 4.0", "etymology=CC BY-SA 4.0", "flashcards=CC BY-SA 4.0"}, licenses)
	var sources []string
	require.NoError(t, f.db.Select(&sources, `SELECT family || '/' || id || '=' || name FROM content_sources WHERE notebook_id = $1 ORDER BY family, item_no`, nbID))
	assert.Equal(t, []string{
		"definitions/beta=Beta Novels", "etymology/alpha=Alpha Dictionary",
		"flashcards/alpha=Alpha Dictionary", "flashcards/beta=Beta Sentences",
	}, sources)
	var exampleSources []string
	require.NoError(t, f.db.Select(&exampleSources, `SELECT family || ':' || source FROM content_note_examples WHERE notebook_id = $1 ORDER BY family, note_no, item_no`, nbID))
	assert.Equal(t, []string{"definitions:beta:harbour-tales/chapter-2", "flashcards:beta", "flashcards:"}, exampleSources)
	var fieldSources []string
	require.NoError(t, f.db.Select(&fieldSources, `SELECT field || '=' || source_ref FROM content_note_sources WHERE notebook_id = $1 ORDER BY field`, nbID))
	assert.Equal(t, []string{"meaning=alpha:keep the kettle warm", "origin=alpha:keep the kettle warm"}, fieldSources)
	var originSources []string
	require.NoError(t, f.db.Select(&originSources, `SELECT field || '=' || source_ref FROM content_origin_sources WHERE notebook_id = $1`, nbID))
	assert.Equal(t, []string{"meaning=alpha:glorbare"}, originSources)

	// --- Pull gives back the same notebook ---
	pull, err := f.notebookHandler.PullNotebook(ownerCtx, connect.NewRequest(&apiv1.PullNotebookRequest{NotebookId: nbID}))
	require.NoError(t, err)
	toFiles := func(in []*apiv1.NotebookFile) []notebook.NotebookFile {
		var out []notebook.NotebookFile
		for _, pf := range in {
			family, p, _ := strings.Cut(pf.Path, "/")
			out = append(out, notebook.NotebookFile{Family: family, Path: p, Content: pf.Content})
		}
		return out
	}
	pushed, err := notebook.ParseBundle(nbID, toFiles(openWordsBundle(t)))
	require.NoError(t, err)
	pulled, err := notebook.ParseBundle(nbID, toFiles(pull.Msg.Files))
	require.NoError(t, err)
	assert.Equal(t, pushed, pulled, "push followed by pull is lossless")

	// --- Notebook detail (the flashcards family is the page) ---
	detail, err := f.notebookHandler.GetNotebookDetail(ownerCtx, connect.NewRequest(&apiv1.GetNotebookDetailRequest{NotebookId: nbID}))
	require.NoError(t, err)
	assert.Equal(t, "CC BY-SA 4.0", detail.Msg.License)
	assert.Equal(t, "https://creativecommons.org/licenses/by-sa/4.0/", detail.Msg.LicenseUrl)
	assert.Equal(t, []string{"Alpha Dictionary", "Beta Sentences", "Beta Novels"}, sourceNames(detail.Msg.Sources),
		"the page's family first; the etymology family's alpha is the same source, listed once")
	word := findWord(t, detail.Msg, "keep the kettle warm")
	assert.Equal(t, []string{"We kept the kettle warm all week in case the offer came through.", "Mira keeps the kettle warm for her brother's visits."}, word.Examples,
		"examples stays as it was")
	require.Len(t, word.ExampleDetails, 2)
	assert.Equal(t, "kept the kettle warm", word.ExampleDetails[0].Highlight)
	assert.Equal(t, &apiv1.Attribution{SourceId: "beta", Name: "Beta Sentences", License: "CC BY 2.0 FR", Link: "https://beta.example.org/"},
		word.ExampleDetails[0].Source, "a source without a link template links its url")
	assert.Nil(t, word.ExampleDetails[1].Source, "an example without a source is the author's own")
	require.Contains(t, word.FieldSources, "meaning")
	assert.Equal(t, "https://alpha.example.org/wiki/keep%20the%20kettle%20warm", word.FieldSources["meaning"].Link, "the ref is URL-encoded into the link")
	assert.Equal(t, "Alpha Dictionary", word.FieldSources["origin"].Name)

	// --- Etymology page: origins and definitions resolve per family ---
	etym, err := f.notebookHandler.GetEtymologyNotebook(ownerCtx, connect.NewRequest(&apiv1.GetEtymologyNotebookRequest{NotebookId: nbID}))
	require.NoError(t, err)
	assert.Equal(t, "CC BY-SA 4.0", etym.Msg.License)
	require.Len(t, etym.Msg.Origins, 1)
	assert.Equal(t, "https://alpha.example.org/wiki/glorbare", etym.Msg.Origins[0].FieldSources["meaning"].Link)

	// --- Word → Meaning cards carry the attribution (shown after the answer) ---
	start, err := f.quizHandler.StartQuiz(ownerCtx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: []string{nbID}, IncludeUnstudied: true}))
	require.NoError(t, err)
	byEntry := make(map[string]*apiv1.Flashcard)
	for _, c := range start.Msg.Flashcards {
		byEntry[c.Entry] = c
	}
	kettle := byEntry["keep the kettle warm"]
	require.NotNil(t, kettle)
	require.Len(t, kettle.Examples, 2)
	assert.Equal(t, "Beta Sentences", kettle.Examples[0].GetSource().GetName())
	assert.Nil(t, kettle.Examples[1].Source)

	// --- Each family resolves its refs against its own sources, on the
	// server's Reader over the stored content ---
	reader, err := notebook.NewContentReader(ctx, notebook.NewContentRepository(f.db), nil)
	require.NoError(t, err)
	assert.Equal(t, &notebook.Attribution{SourceID: "beta", Name: "Beta Novels", License: "Public domain",
		Link: "https://beta-novels.example.org/books/harbour-tales/chapter-2"},
		reader.SourceResolver(nbID, notebook.FamilyDefinitions).Resolve("beta:harbour-tales/chapter-2"),
		"the definitions family's beta")
	assert.Equal(t, "Beta Sentences", reader.SourceResolver(nbID, notebook.FamilyFlashcards).Resolve("beta").Name,
		"the flashcards family's beta")

	// --- Meaning → Word: nothing sent before the answer names a ref or link ---
	reverse, err := f.quizHandler.StartReverseQuiz(ownerCtx, connect.NewRequest(&apiv1.StartReverseQuizRequest{NotebookIds: []string{nbID}, IncludeUnstudied: true}))
	require.NoError(t, err)
	require.NotEmpty(t, reverse.Msg.Flashcards)
	assertNoAttribution(t, reverse.Msg)

	// --- Relearn: a word missed in Meaning → Word carries no attribution; one
	// missed in Word → Meaning (from the sourced-idioms catalog notebook) does ---
	f.importCatalogNotebooks(t, "sourced-idioms")
	reverseCards, err := f.svc.LoadReverseCards(f.ownerID, []string{nbID}, false, true, nil)
	require.NoError(t, err)
	missedReverse := false
	for _, c := range reverseCards {
		if c.Expression == "keep the kettle warm" {
			require.NoError(t, f.svc.SaveReverseResult(ctx, f.ownerID, c, quiz.GradeResult{Correct: false, Quality: 1}, 1000))
			missedReverse = true
		}
	}
	require.True(t, missedReverse)
	cards, err := f.svc.LoadCards(f.ownerID, []string{"sourced-idioms"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	require.NoError(t, f.svc.SaveResult(ctx, f.ownerID, cards[0], quiz.GradeResult{Correct: false, Quality: 1}, 1000))
	relearn, err := f.quizHandler.StartRelearnQuiz(ownerCtx, connect.NewRequest(&apiv1.StartRelearnQuizRequest{WindowHours: 24}))
	require.NoError(t, err)
	var sawReverse, sawRecognition bool
	for _, c := range relearn.Msg.Cards {
		switch c.Entry {
		case "keep the kettle warm":
			sawReverse = true
			assert.Equal(t, apiv1.QuizType_QUIZ_TYPE_REVERSE, c.SourceQuizType)
			assertNoAttribution(t, c)
		case "leave the porch light on":
			sawRecognition = true
			assert.Equal(t, apiv1.QuizType_QUIZ_TYPE_STANDARD, c.SourceQuizType)
			require.NotEmpty(t, c.Examples)
			assert.Equal(t, "https://beta.example.org/sentences/31415", c.Examples[0].GetSource().GetLink())
		}
	}
	assert.True(t, sawReverse, "the Meaning → Word miss is in Relearn")
	assert.True(t, sawRecognition, "the Word → Meaning miss is in Relearn")
}

// assertNoAttribution fails when msg mentions any source of the open-words
// notebook: its ids' links, names or refs.
func assertNoAttribution(t *testing.T, msg proto.Message) {
	t.Helper()
	data, err := protojson.Marshal(msg)
	require.NoError(t, err)
	for _, leak := range []string{"example.org", "Alpha Dictionary", "Beta Sentences", "Beta Novels", "sourceId", "keep%20the%20kettle"} {
		assert.NotContains(t, string(data), leak)
	}
}

// Single-family notebooks: a definitions book and an etymology notebook carry
// their sources; a notebook without sources gives empty fields and is
// otherwise unchanged.
func TestNotebookSources_CatalogNotebooks_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	f.importCatalogNotebooks(t, "sourced-idioms", "sourced-words", "sourced-roots", "idioms")
	ctx := testutil.WithTestUser(context.Background(), f.ownerID)
	detail := func(id string) *apiv1.GetNotebookDetailResponse {
		resp, err := f.notebookHandler.GetNotebookDetail(ctx, connect.NewRequest(&apiv1.GetNotebookDetailRequest{NotebookId: id}))
		require.NoError(t, err)
		return resp.Msg
	}

	idioms := detail("sourced-idioms")
	porch := findWord(t, idioms, "leave the porch light on")
	assert.Equal(t, "https://beta.example.org/sentences/31415", porch.ExampleDetails[0].GetSource().GetLink())
	assert.Equal(t, "https://alpha.example.org/wiki/leave%20the%20porch%20light%20on", porch.FieldSources["meaning"].GetLink())
	assert.Equal(t, []string{"Alpha Dictionary", "Beta Sentences"}, sourceNames(idioms.Sources))

	words := detail("sourced-words")
	assert.Equal(t, "CC BY-SA 4.0", words.License)
	drizzle := findWord(t, words, "drizzlesome")
	assert.Equal(t, &apiv1.Attribution{SourceId: "gamma", Name: "Gamma Public Domain Novels", License: "Public domain", Link: "https://gamma.example.org/"},
		drizzle.ExampleDetails[0].Source)
	assert.Equal(t, "https://alpha.example.org/wiki/drizzlesome", drizzle.FieldSources["meaning"].GetLink())

	roots, err := f.notebookHandler.GetEtymologyNotebook(ctx, connect.NewRequest(&apiv1.GetEtymologyNotebookRequest{NotebookId: "sourced-roots"}))
	require.NoError(t, err)
	assert.Equal(t, []string{"Alpha Dictionary"}, sourceNames(roots.Msg.Sources))
	require.Len(t, roots.Msg.Origins, 1)
	assert.Equal(t, "https://alpha.example.org/wiki/plimtare", roots.Msg.Origins[0].FieldSources["meaning"].GetLink())
	assert.Empty(t, roots.Msg.Origins[0].FieldSources["note"], "the author's own note has no source")

	plain := detail("idioms")
	assert.Empty(t, plain.License)
	assert.Empty(t, plain.LicenseUrl)
	assert.Empty(t, plain.Sources)
	callItADay := findWord(t, plain, "call it a day")
	assert.Equal(t, []string{"We've done enough for now, so let's call it a day."}, callItADay.Examples)
	require.Len(t, callItADay.ExampleDetails, 1)
	assert.Nil(t, callItADay.ExampleDetails[0].Source)
	assert.Empty(t, callItADay.FieldSources)
}

// The owner can make their notebook public and private again; only the owner
// can; another signed-in user lists and reads a public notebook, footer
// included, without the owner's learning history; re-pushing keeps the
// visibility; push --visibility sets it on create.
func TestNotebookSources_SetVisibility_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ctx := context.Background()
	ownerCtx := testutil.WithTestUser(ctx, f.ownerID)
	otherCtx := testutil.WithTestUser(ctx, f.otherID)
	nbID := f.pushOpenWords(t, ownerCtx, "")

	// The owner answers a word, so there is learning history to keep private.
	cards, err := f.svc.LoadCards(f.ownerID, []string{nbID}, true, nil)
	require.NoError(t, err)
	require.NotEmpty(t, cards)
	for _, c := range cards {
		if c.Entry == "keep the kettle warm" {
			require.NoError(t, f.svc.SaveResult(ctx, f.ownerID, c, quiz.GradeResult{Correct: true, Quality: 5}, 1000))
		}
	}

	setVisibility := func(ctx context.Context, id, visibility string) error {
		_, err := f.notebookHandler.SetNotebookVisibility(ctx, connect.NewRequest(&apiv1.SetNotebookVisibilityRequest{NotebookId: id, Visibility: visibility}))
		return err
	}
	assertCode := func(err error, status connect.Code, code string) {
		t.Helper()
		require.Error(t, err)
		assert.Equal(t, status, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error "+code+")")
	}
	visibleTo := func(userID int64) bool {
		summaries, err := f.svc.LoadNotebookSummaries(userID, true)
		require.NoError(t, err)
		for _, s := range summaries {
			if s.NotebookID == nbID {
				return true
			}
		}
		return false
	}

	require.False(t, visibleTo(f.otherID), "a pushed notebook is private")
	assertCode(setVisibility(otherCtx, nbID, "public"), connect.CodePermissionDenied, "NBV-101")
	assertCode(setVisibility(ownerCtx, "nb_does_not_exist", "public"), connect.CodeNotFound, "NBV-102")
	assertCode(setVisibility(ownerCtx, nbID, "everyone"), connect.CodeInvalidArgument, "NBV-103")

	require.NoError(t, setVisibility(ownerCtx, nbID, "public"))
	assert.True(t, visibleTo(f.otherID), "a public notebook is listed for another user")
	var owner int64
	require.NoError(t, f.db.Get(&owner, `SELECT owner_user_id FROM notebooks WHERE notebook_id = $1`, nbID))
	assert.Equal(t, f.ownerID, owner, "the author still owns the public notebook")

	other, err := f.notebookHandler.GetNotebookDetail(otherCtx, connect.NewRequest(&apiv1.GetNotebookDetailRequest{NotebookId: nbID}))
	require.NoError(t, err)
	assert.Equal(t, "CC BY-SA 4.0", other.Msg.License, "every viewer sees the license")
	assert.NotEmpty(t, other.Msg.Sources, "every viewer sees the sources")
	kettle := findWord(t, other.Msg, "keep the kettle warm")
	assert.Empty(t, kettle.LearnedLogs, "another user doesn't see the owner's learning history")
	assert.Equal(t, "Beta Sentences", kettle.ExampleDetails[0].GetSource().GetName())
	mine, err := f.notebookHandler.GetNotebookDetail(ownerCtx, connect.NewRequest(&apiv1.GetNotebookDetailRequest{NotebookId: nbID}))
	require.NoError(t, err)
	assert.NotEmpty(t, findWord(t, mine.Msg, "keep the kettle warm").LearnedLogs, "the owner sees their own history")

	// Re-pushing keeps it public and owned.
	assert.Equal(t, nbID, f.pushOpenWords(t, ownerCtx, ""))
	assert.True(t, visibleTo(f.otherID), "a re-push keeps the visibility")

	require.NoError(t, setVisibility(ownerCtx, nbID, "private"))
	assert.False(t, visibleTo(f.otherID))
	_, err = f.notebookHandler.GetNotebookDetail(otherCtx, connect.NewRequest(&apiv1.GetNotebookDetailRequest{NotebookId: nbID}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	// push --visibility public on create.
	resp, err := f.notebookHandler.PushNotebook(otherCtx, connect.NewRequest(&apiv1.PushNotebookRequest{
		Kind: "Flashcard", Name: "Sourced Idioms", Visibility: "public", Files: catalogBundle(t, "flashcards", "sourced-idioms"),
	}))
	require.NoError(t, err)
	var visibility string
	require.NoError(t, f.db.Get(&visibility, `SELECT visibility FROM notebooks WHERE notebook_id = $1`, resp.Msg.NotebookId))
	assert.Equal(t, notebook.VisibilityPublic, visibility)
	_, err = f.notebookHandler.PushNotebook(otherCtx, connect.NewRequest(&apiv1.PushNotebookRequest{
		Kind: "Flashcard", Name: "Sourced Idioms", Visibility: "everyone", Files: catalogBundle(t, "flashcards", "sourced-idioms"),
	}))
	assertCode(err, connect.CodeInvalidArgument, "NBV-103")
}

// catalogBundle reads a single-family catalog notebook as a push carries it.
func catalogBundle(t *testing.T, family, id string) []*apiv1.NotebookFile {
	t.Helper()
	dir := filepath.Join("examples", family, id)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var files []*apiv1.NotebookFile
	for _, e := range entries {
		content, err := os.ReadFile(filepath.Join(dir, e.Name()))
		require.NoError(t, err)
		files = append(files, &apiv1.NotebookFile{Path: e.Name(), Content: content})
	}
	return files
}
