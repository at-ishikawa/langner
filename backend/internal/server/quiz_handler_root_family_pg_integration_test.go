package server

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/bootstrap"
	"github.com/at-ishikawa/langner/internal/clicmd"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
	"github.com/at-ishikawa/langner/schemas"
)

// The Root Family quiz end to end against Postgres, built the way the server
// builds it: config.example.yml, the example notebooks imported into the
// content tables (examples/etymology + examples/definitions
// root-families-demo, with look_alikes, prefixes, a suffix, a root declared in
// two units, synonym roots, a one-word root and a two-root word), the DB
// state repositories from bootstrap, and the Connect handlers. Per
// verify-data-features-with-example-notebooks, no hand-built family or round.

const rootFamilyNotebook = "root-families-demo"

// rootFamilyAnswerKey is the example notebook's root of each word ("" for a
// look-alike), as declared in examples/definitions/root-families-demo.
var rootFamilyAnswerKey = map[string]string{
	"glorbify": "glorbare", "reglorbant": "glorbare", "glorpish": "glorbare", "glorbescent": "glorbare", "glorbivexant": "glorbare+vexanare",
	"vexanate": "vexanare", "transvexant": "vexanare", "vexantry": "vexanare",
	"plimtic": "plimtor", "plimtomania": "plimtor",
	"skarvid": "skarvus", "unskarvable": "skarvus",
	"glorbin": "", "vexanthe": "",
	// examples/definitions/roots-untyped: the lone root of its notebook.
	"ductile": "ducere", "abduct": "ducere", "subduct": "ducere",
}

// rootFamilyMemberNotes is the note of each word of
// examples/definitions/root-families-demo that has one; every other word has
// none.
var rootFamilyMemberNotes = map[string]string{
	"glorbify":   `Link: shining → making something shine. From L. glorbare, "to shine."`,
	"reglorbant": `Link: re- "again" + shining → bright once more.`,
	"vexanate":   `Link: carrying → moving things between places. From L. vexanare, "to carry."`,
}

var rootFamilyMeanings = map[string]string{
	"glorbare": "to shine", "vexanare": "to carry", "plimtor": "to fear", "skarvus": "to be afraid",
	"ducere": "to lead",
}

type rootFamilyFixture struct {
	db  *sqlx.DB
	cfg *config.Config
	svc *quiz.Service
	h   *QuizHandler
}

func setupRootFamilyFixture(t *testing.T) rootFamilyFixture {
	t.Helper()
	dsn := os.Getenv(integrationDBEnv)
	if dsn == "" {
		t.Skipf("%s not set; skipping live-Postgres root family coverage", integrationDBEnv)
	}
	root := rootFamilyRepoRoot(t)
	oldWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(root))
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	db, err := sqlx.Open("pgx", database.WithServerQueryMode(dsn))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))

	loader, err := config.NewConfigLoader("config.example.yml")
	require.NoError(t, err)
	cfg, err := loader.Load()
	require.NoError(t, err)
	_, err = clicmd.ImportShippedContent(context.Background(), cfg, db, io.Discard)
	require.NoError(t, err)

	f := rootFamilyFixture{db: db, cfg: cfg}
	f.svc, f.h = f.newHandler()
	return f
}

// newHandler builds a FRESH Service + handler the way serverapp does: a new
// server instance holds no state from any earlier one.
func (f rootFamilyFixture) newHandler() (*quiz.Service, *QuizHandler) {
	repos := bootstrap.BuildStateRepositories(f.cfg.Notebooks, f.cfg.Quiz, f.db)
	svc := quiz.NewService(f.cfg.Notebooks, inference.StaticResolver(mock.NewClient()), map[string]rapidapi.Response{}, repos.Learning, f.cfg.Quiz)
	svc.SetHistoryStore(repos.HistoryStore)
	svc.SetSkipStores(repos.SkipFlags, repos.Note, repos.Origin)
	svc.SetContent(notebook.NewContentRepository(f.db), nil)
	svc.SetNotebookACL(repos.ACL)
	svc.SetRootFamilyRepository(repos.RootFamily)
	svc.SetAnswerGradeRepository(repos.AnswerGrades)
	svc.SetIntervalSchedules(repos.Intervals)
	h := NewQuizHandler(svc)
	h.SetNoteRepository(repos.Note)
	return svc, h
}

func rootFamilyRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "config.example.yml")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, parent, dir, "config.example.yml not found")
		dir = parent
	}
}

func (f rootFamilyFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.Get(&n, query, args...))
	return n
}

// wordStateFingerprint is every word-level learning-history row (logs and
// exclusions) as one string, so a test can prove a round neither added nor
// changed any of them.
func (f rootFamilyFixture) wordStateFingerprint(t *testing.T) string {
	t.Helper()
	var parts []string
	for _, table := range []string{"learning_logs", "note_skip_flags", "origin_skip_flags"} {
		var s string
		require.NoError(t, f.db.Get(&s, `SELECT COALESCE(string_agg(t::text, ';' ORDER BY t.id), '') FROM `+table+` t`))
		parts = append(parts, table+"="+s)
	}
	return strings.Join(parts, "\n")
}

func userCtx(userID int64) context.Context {
	return auth.WithUserID(context.Background(), userID)
}

func (f rootFamilyFixture) start(t *testing.T, h *QuizHandler, userID int64) []*apiv1.RootFamilyRound {
	t.Helper()
	res, err := h.StartRootFamilyQuiz(userCtx(userID), connect.NewRequest(&apiv1.StartRootFamilyQuizRequest{NotebookIds: []string{rootFamilyNotebook}}))
	require.NoError(t, err)
	return res.Msg.GetRounds()
}

// answer sorts a round by the answer key and names every group. wrong swaps
// the first word of the first two groups (or moves a word to Not related in a
// one-family round).
func answer(t *testing.T, round *apiv1.RootFamilyRound, wrong bool) *apiv1.SubmitRootFamilyRoundRequest {
	t.Helper()
	req := &apiv1.SubmitRootFamilyRoundRequest{Families: round.GetFamilies(), Targets: round.GetTargets()}
	groupOf := make(map[string]int)
	for i, k := range round.GetFamilies() {
		groupOf[k.GetOrigin()] = i
		req.Groups = append(req.Groups, &apiv1.RootFamilyGroup{Meaning: rootFamilyMeanings[k.GetOrigin()]})
	}
	for _, w := range round.GetWords() {
		roots, ok := rootFamilyAnswerKey[w]
		require.True(t, ok, "round word %q is not in the example notebook", w)
		var homes []int
		for _, root := range strings.Split(roots, "+") {
			if g, inRound := groupOf[root]; inRound {
				homes = append(homes, g)
			}
		}
		if roots == "" {
			req.NotRelated = append(req.NotRelated, w)
			continue
		}
		require.Len(t, homes, 1, "word %q must have exactly one home group in this round", w)
		req.Groups[homes[0]].Words = append(req.Groups[homes[0]].Words, w)
	}
	if wrong {
		if len(req.Groups) > 1 {
			a, b := req.Groups[0], req.Groups[1]
			a.Words[0], b.Words[0] = b.Words[0], a.Words[0]
		} else {
			req.NotRelated = append(req.NotRelated, req.Groups[0].Words[0])
			req.Groups[0].Words = req.Groups[0].Words[1:]
		}
	}
	return req
}

func (f rootFamilyFixture) dueCount(t *testing.T, h *QuizHandler, userID int64) int {
	t.Helper()
	res, err := h.GetRootFamilyOptions(userCtx(userID), connect.NewRequest(&apiv1.GetRootFamilyOptionsRequest{}))
	require.NoError(t, err)
	for _, n := range res.Msg.GetNotebooks() {
		if n.GetNotebookId() == rootFamilyNotebook {
			assert.Equal(t, int32(4), n.GetFamilyCount(), "glorbare, vexanare, plimtor, skarvus (not the one-word zundrare)")
			return int(n.GetDueFamilyCount())
		}
	}
	require.Fail(t, "the example notebook has no root families")
	return 0
}

func TestRootFamily_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	ctx := context.Background()
	userID, err := dbseed.SeedUser(ctx, f.db, "root-family-test", "")
	require.NoError(t, err)

	// Seed real word-level state through the real write paths: a Standard
	// answer and an Exclude on words of the same notebook.
	cards, err := f.svc.LoadCards(userID, []string{rootFamilyNotebook}, true, nil)
	require.NoError(t, err)
	require.NotEmpty(t, cards)
	require.NoError(t, f.svc.SaveResult(ctx, userID, cards[0], quiz.GradeResult{Correct: true, Quality: 4}, 1000))
	require.NoError(t, f.svc.SkipWord(userID, quiz.CardInfoFromCard(cards[1]), "", []notebook.QuizType{notebook.QuizTypeNotebook}))
	wordState := f.wordStateFingerprint(t)
	require.Equal(t, 1, f.count(t, `SELECT count(*) FROM learning_logs`))

	require.Equal(t, 4, f.dueCount(t, f.h, userID), "every family is due before it was ever sorted")
	require.Equal(t, 2, f.count(t, `SELECT count(*) FROM content_origin_look_alikes WHERE notebook_id = $1`, rootFamilyNotebook),
		"look_alikes are stored in the content tables")

	t.Run("a wrong sort keeps its families due; a perfect one advances them; no word log is written", func(t *testing.T) {
		rounds := f.start(t, f.h, userID)
		require.NotEmpty(t, rounds)
		for i, round := range rounds {
			res, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(answer(t, round, i == 0)))
			require.NoError(t, err)
			for _, r := range res.Msg.GetFamilies() {
				assert.Equal(t, i != 0, r.GetCorrect(), "family %s", r.GetOrigin())
				assert.NotEmpty(t, r.GetMembers())
				assert.NotEmpty(t, r.GetMeaning())
			}
			for _, la := range res.Msg.GetLookAlikes() {
				assert.True(t, la.GetPlacedCorrectly())
				assert.NotEmpty(t, la.GetNote(), "look_alikes notes survive the content tables")
			}
		}

		wrongFamilies := len(rounds[0].GetFamilies())
		assert.Equal(t, wrongFamilies, f.dueCount(t, f.h, userID), "only the wrongly sorted families stay due")
		assert.Equal(t, 4, f.count(t, `SELECT count(*) FROM root_family_logs WHERE user_id = $1`, userID), "one log per family")
		assert.Equal(t, wrongFamilies, f.count(t, `SELECT count(*) FROM root_family_logs WHERE status = 'misunderstood'`))
		assert.Zero(t, f.count(t, `SELECT count(*) FROM root_family_logs WHERE status = 'understood' AND interval_days < 1`))
		assert.Equal(t, wordState, f.wordStateFingerprint(t), "a round never creates or modifies a word-level learning record")

		// The still-due families come back and can be fixed.
		again := f.start(t, f.h, userID)
		require.NotEmpty(t, again)
		for _, round := range again {
			_, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(answer(t, round, false)))
			require.NoError(t, err)
		}
		assert.Zero(t, f.dueCount(t, f.h, userID))
		assert.Empty(t, f.start(t, f.h, userID), "nothing is due, so no round")
		assert.Equal(t, wordState, f.wordStateFingerprint(t))
	})

	t.Run("Exclude removes a family from rounds; Resume brings it back", func(t *testing.T) {
		other, err := dbseed.SeedUser(ctx, f.db, "root-family-exclude", "")
		require.NoError(t, err)
		key := &apiv1.RootFamilyKey{NotebookId: rootFamilyNotebook, Origin: "plimtor", Language: "Greek"}
		_, err = f.h.ExcludeRootFamily(userCtx(other), connect.NewRequest(&apiv1.ExcludeRootFamilyRequest{Key: key}))
		require.NoError(t, err)

		hasPlimtor := func(rounds []*apiv1.RootFamilyRound) bool {
			for _, r := range rounds {
				for _, k := range r.GetFamilies() {
					if k.GetOrigin() == "plimtor" {
						return true
					}
				}
			}
			return false
		}
		assert.False(t, hasPlimtor(f.start(t, f.h, other)))
		excluded, err := f.h.ListExcludedRootFamilies(userCtx(other), connect.NewRequest(&apiv1.ListExcludedRootFamiliesRequest{NotebookId: rootFamilyNotebook}))
		require.NoError(t, err)
		require.Len(t, excluded.Msg.GetFamilies(), 1)
		assert.Equal(t, "plimtor", excluded.Msg.GetFamilies()[0].GetKey().GetOrigin())

		_, err = f.h.ResumeRootFamily(userCtx(other), connect.NewRequest(&apiv1.ResumeRootFamilyRequest{Key: key}))
		require.NoError(t, err)
		assert.True(t, hasPlimtor(f.start(t, f.h, other)))

		_, err = f.h.ResumeRootFamily(userCtx(other), connect.NewRequest(&apiv1.ResumeRootFamilyRequest{Key: key}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "Couldn't resume this root family. (Error RFQ-110)")
		assert.Equal(t, wordState, f.wordStateFingerprint(t))
	})

	t.Run("rounds resolve statelessly; a stale or foreign round is a coded error and writes nothing", func(t *testing.T) {
		fresh, err := dbseed.SeedUser(ctx, f.db, "root-family-stateless", "")
		require.NoError(t, err)
		round := f.start(t, f.h, fresh)[0]
		before := f.count(t, `SELECT count(*) FROM root_family_logs`)

		_, freshHandler := f.newHandler()
		stale := answer(t, round, false)
		gone := &apiv1.RootFamilyKey{NotebookId: rootFamilyNotebook, Origin: "glorbaroo", Language: "Latin"}
		renamed := func(keys []*apiv1.RootFamilyKey) []*apiv1.RootFamilyKey {
			out := make([]*apiv1.RootFamilyKey, len(keys))
			for i, k := range keys {
				out[i] = k
				if k.GetOrigin() == round.GetFamilies()[0].GetOrigin() {
					out[i] = gone
				}
			}
			return out
		}
		stale.Families, stale.Targets = renamed(stale.Families), renamed(stale.Targets)
		_, err = freshHandler.SubmitRootFamilyRound(userCtx(fresh), connect.NewRequest(stale))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error RFQ-103)")
		assert.NotContains(t, err.Error(), "glorbaroo", "no internal detail on screen")

		foreign := answer(t, round, false)
		foreign.NotRelated = append(foreign.NotRelated, "zundrate")
		_, err = freshHandler.SubmitRootFamilyRound(userCtx(fresh), connect.NewRequest(foreign))
		require.Error(t, err)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error RFQ-104)")
		assert.Equal(t, before, f.count(t, `SELECT count(*) FROM root_family_logs`), "nothing written")

		// The same round, valid, on the fresh instance: no server session is needed.
		res, err := freshHandler.SubmitRootFamilyRound(userCtx(fresh), connect.NewRequest(answer(t, round, false)))
		require.NoError(t, err)
		assert.Len(t, res.Msg.GetFamilies(), len(round.GetFamilies()))
		assert.Equal(t, before+len(round.GetTargets()), f.count(t, `SELECT count(*) FROM root_family_logs`),
			"one row per target; a family targeted by another round is only a companion here")
	})

	t.Run("a save the database rejects is a coded error and writes nothing", func(t *testing.T) {
		round := f.start(t, f.h, userID+1000)[0] // no such user: the insert violates the users foreign key
		before := f.count(t, `SELECT count(*) FROM root_family_logs`)
		_, err := f.h.SubmitRootFamilyRound(userCtx(userID+1000), connect.NewRequest(answer(t, round, false)))
		require.Error(t, err)
		assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "Couldn't save this round. (Error RFQ-101)")
		assert.Equal(t, before, f.count(t, `SELECT count(*) FROM root_family_logs`))
	})
}

// The excluded root families of an etymology notebook are listed a page at a
// time, newest exclusion first, with their total; only the caller's own
// exclusions, and only of a notebook the caller can see.
func TestRootFamily_ListExcluded_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	ctx := context.Background()
	owner, err := dbseed.SeedUser(ctx, f.db, "root-family-excluded-owner", "")
	require.NoError(t, err)
	stranger, err := dbseed.SeedUser(ctx, f.db, "root-family-excluded-stranger", "")
	require.NoError(t, err)

	exclude := func(userID int64, origin, language string) {
		t.Helper()
		key := &apiv1.RootFamilyKey{NotebookId: rootFamilyNotebook, Origin: origin, Language: language}
		_, err := f.h.ExcludeRootFamily(userCtx(userID), connect.NewRequest(&apiv1.ExcludeRootFamilyRequest{Key: key}))
		require.NoError(t, err)
	}
	exclude(owner, "glorbare", "Latin")
	exclude(owner, "vexanare", "Latin")
	exclude(owner, "plimtor", "Greek")
	exclude(stranger, "skarvus", "Latin")

	list := func(userID int64, pageSize, offset int32) (*apiv1.ListExcludedRootFamiliesResponse, error) {
		res, err := f.h.ListExcludedRootFamilies(userCtx(userID), connect.NewRequest(&apiv1.ListExcludedRootFamiliesRequest{
			NotebookId: rootFamilyNotebook, PageSize: pageSize, Offset: offset,
		}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	origins := func(res *apiv1.ListExcludedRootFamiliesResponse) []string {
		var out []string
		for _, fam := range res.GetFamilies() {
			out = append(out, fam.GetKey().GetOrigin())
		}
		return out
	}

	first, err := list(owner, 2, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"plimtor", "vexanare"}, origins(first), "newest exclusion first")
	assert.Equal(t, int32(3), first.GetTotalCount(), "the stranger's exclusion is not the owner's")
	assert.Equal(t, "to fear", first.GetFamilies()[0].GetMeaning())
	assert.NotEmpty(t, first.GetFamilies()[0].GetNotebookName())

	second, err := list(owner, 2, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"glorbare"}, origins(second))
	assert.Equal(t, int32(3), second.GetTotalCount())

	theirs, err := list(stranger, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"skarvus"}, origins(theirs))

	_, err = list(owner, 101, 0)
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "Couldn't load the excluded root families. (Error RFQ-120)")

	// Resuming from the list takes the family off it.
	_, err = f.h.ResumeRootFamily(userCtx(owner), connect.NewRequest(&apiv1.ResumeRootFamilyRequest{
		Key: &apiv1.RootFamilyKey{NotebookId: rootFamilyNotebook, Origin: "plimtor", Language: "Greek"},
	}))
	require.NoError(t, err)
	after, err := list(owner, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"vexanare", "glorbare"}, origins(after))
	assert.Equal(t, int32(2), after.GetTotalCount())

	// A notebook the caller can't see is not found, not an empty page.
	require.NoError(t, notebook.NewNotebookACLRepository(f.db).UpsertOwnership(ctx, rootFamilyNotebook, &stranger, notebook.VisibilityPrivate))
	_, err = list(owner, 0, 0)
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "Couldn't load the excluded root families. (Error RFQ-113)")
}

// The feedback breaks every word of a family down into ALL its origin parts —
// prefixes and suffixes too, with the meanings the etymology notebook
// declares — resolved the same way the word joined the family.
func TestRootFamily_MemberOriginBreakdown_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "root-family-breakdown", "")
	require.NoError(t, err)

	var parts []*apiv1.WordOriginPart
	for _, round := range f.start(t, f.h, userID) {
		res, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(answer(t, round, false)))
		require.NoError(t, err)
		for _, fam := range res.Msg.GetFamilies() {
			for _, m := range fam.GetMembers() {
				if fam.GetOrigin() == "glorbare" && m.GetWord() == "reglorbant" {
					parts = m.GetParts()
				}
			}
		}
	}
	type part struct{ Origin, Type, Meaning string }
	var got []part
	for _, p := range parts {
		got = append(got, part{p.GetOrigin(), p.GetType(), p.GetMeaning()})
	}
	assert.Equal(t, []part{
		{"re", "prefix", "again, back"},
		{"glorbare", "root", "to shine"},
		{"ant", "suffix", "one who, that which"},
	}, got, "reglorbant's breakdown, in its origin_parts order")
}

// A Roots session over several notebooks mixes the due families with each
// other across notebooks and units: a round holds a non-due companion only
// when its one due family would have nothing else to sort against. The
// session asks and saves exactly the start screen's count.
func TestRootFamily_SessionMixesDueRootsAcrossNotebooks_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "root-family-mix", "")
	require.NoError(t, err)

	opts, err := f.h.GetRootFamilyOptions(userCtx(userID), connect.NewRequest(&apiv1.GetRootFamilyOptionsRequest{}))
	require.NoError(t, err)
	due := 0
	var ids []string
	for _, n := range opts.Msg.GetNotebooks() {
		due += int(n.GetDueFamilyCount())
		ids = append(ids, n.GetNotebookId())
	}
	require.Greater(t, due, 3, "the examples have due roots in several notebooks")

	for attempt := 0; attempt < 5; attempt++ { // composition is random per start
		res, err := f.h.StartRootFamilyQuiz(userCtx(userID), connect.NewRequest(&apiv1.StartRootFamilyQuizRequest{NotebookIds: ids}))
		require.NoError(t, err)
		targets, crossNotebook := 0, false
		for _, r := range res.Msg.GetRounds() {
			targets += len(r.GetTargets())
			notebooks := map[string]bool{}
			for _, k := range r.GetFamilies() {
				notebooks[k.GetNotebookId()] = true
			}
			if len(notebooks) > 1 && len(r.GetTargets()) > 1 {
				crossNotebook = true
			}
			if len(r.GetTargets()) > 1 {
				assert.Len(t, r.GetFamilies(), len(r.GetTargets()), "a round of several due roots has no companion: %v", r.GetFamilies())
			}
		}
		assert.Equal(t, due, targets, "the session asks exactly the start screen's count")
		assert.True(t, crossNotebook, "due roots of different notebooks share a round")
	}
}

// The feedback gives each member word its definition's note as written — the
// example notebooks' "Link: …" sentences survive the import into the content
// tables and come back on the member — empty for a word without one. A word
// declared in two notebooks (roots-demo's confection has no note; the
// latin-verbs etymology notebook declares it again with one) keeps one note.
func TestRootFamily_MemberNote_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "root-family-note", "")
	require.NoError(t, err)

	notes := make(map[string]string)
	collect := func(res *connect.Response[apiv1.SubmitRootFamilyRoundResponse]) {
		for _, fam := range res.Msg.GetFamilies() {
			for _, m := range fam.GetMembers() {
				notes[m.GetWord()] = m.GetNote()
			}
		}
	}
	for _, round := range f.start(t, f.h, userID) {
		res, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(answer(t, round, false)))
		require.NoError(t, err)
		collect(res)
	}
	require.Contains(t, notes, "glorpish")
	for word, note := range notes {
		assert.Equal(t, rootFamilyMemberNotes[word], note, "%s's note, as written; empty for a word without one", word)
	}
	for word := range rootFamilyMemberNotes {
		assert.Contains(t, notes, word)
	}

	// The Standard card built from the same imported content carries the note
	// too, for its result card.
	cards, err := f.svc.LoadCards(userID, []string{rootFamilyNotebook}, true, nil)
	require.NoError(t, err)
	cardNotes := make(map[string]string)
	for _, c := range cards {
		cardNotes[c.Entry] = c.WordDetail.Note
	}
	assert.Equal(t, rootFamilyMemberNotes["glorbify"], cardNotes["glorbify"])
	require.Contains(t, cardNotes, "glorpish")
	assert.Empty(t, cardNotes["glorpish"])

	// latin-verbs: every word in Not related, no meaning — a wrong round still
	// shows every member with its note.
	res, err := f.h.StartRootFamilyQuiz(userCtx(userID), connect.NewRequest(&apiv1.StartRootFamilyQuizRequest{NotebookIds: []string{"latin-verbs"}}))
	require.NoError(t, err)
	require.NotEmpty(t, res.Msg.GetRounds())
	for _, round := range res.Msg.GetRounds() {
		req := &apiv1.SubmitRootFamilyRoundRequest{Families: round.GetFamilies(), Targets: round.GetTargets(), NotRelated: round.GetWords()}
		for range round.GetFamilies() {
			req.Groups = append(req.Groups, &apiv1.RootFamilyGroup{})
		}
		sub, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(req))
		require.NoError(t, err)
		collect(sub)
	}
	require.Contains(t, notes, "confection")
	assert.Equal(t, `con- ("together") + fect (from facere, "to make") = something put together`, notes["confection"])
}
