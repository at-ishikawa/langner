package server

import (
	"context"
	"sort"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/bootstrap"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/learning"
)

// Root families missed in the Roots quiz are re-drilled in Relearn, end to
// end against Postgres with the server's own construction (config.example.yml,
// the root-families-demo example notebooks imported into the content tables,
// bootstrap's DB repositories, the Connect handlers).

func relearnStart(t *testing.T, h *QuizHandler, userID int64) *apiv1.StartRelearnQuizResponse {
	t.Helper()
	res, err := h.StartRelearnQuiz(userCtx(userID), connect.NewRequest(&apiv1.StartRelearnQuizRequest{WindowHours: 24}))
	require.NoError(t, err)
	return res.Msg
}

func relearnTargetOrigins(res *apiv1.StartRelearnQuizResponse) []string {
	var out []string
	for _, r := range res.GetRootFamilyRounds() {
		for _, k := range r.GetTargets() {
			out = append(out, k.GetOrigin())
		}
	}
	sort.Strings(out)
	return out
}

func relearnRequest(req *apiv1.SubmitRootFamilyRoundRequest) *apiv1.SubmitRelearnRootFamilyRoundRequest {
	return &apiv1.SubmitRelearnRootFamilyRoundRequest{Families: req.GetFamilies(), Groups: req.GetGroups(), NotRelated: req.GetNotRelated()}
}

func TestRelearnRootFamily_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "relearn-root-family", "")
	require.NoError(t, err)
	assert.Empty(t, relearnStart(t, f.h, userID).GetRootFamilyRounds(), "nothing missed yet")

	// Play the Roots quiz: the first round wrong, every other round right.
	rounds := f.start(t, f.h, userID)
	require.NotEmpty(t, rounds)
	var missed []string
	for i, round := range rounds {
		_, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(answer(t, round, i == 0)))
		require.NoError(t, err)
		if i == 0 {
			for _, k := range round.GetFamilies() {
				missed = append(missed, k.GetOrigin())
			}
		}
	}
	sort.Strings(missed)

	t.Run("StartRelearnQuiz re-drills exactly the missed families", func(t *testing.T) {
		res := relearnStart(t, f.h, userID)
		assert.Equal(t, missed, relearnTargetOrigins(res))
		assert.Zero(t, res.GetUndrillableRootFamilies())
		for _, r := range res.GetRootFamilyRounds() {
			assert.NotEmpty(t, r.GetRound().GetWords())
			assert.True(t, len(r.GetRound().GetFamilies()) >= 2 || r.GetRound().GetHasNotRelatedGroup(), "a round always has something to sort against")
		}
		other, err := dbseed.SeedUser(context.Background(), f.db, "relearn-root-family-other", "")
		require.NoError(t, err)
		assert.Empty(t, relearnStart(t, f.h, other).GetRootFamilyRounds(), "another user's misses are not theirs")
	})

	t.Run("a Relearn round, right or wrong, writes nothing", func(t *testing.T) {
		logsBefore := f.count(t, `SELECT count(*) FROM root_family_logs`)
		wordState := f.wordStateFingerprint(t)
		notes := make(map[string]string)
		for _, r := range relearnStart(t, f.h, userID).GetRootFamilyRounds() {
			for _, wrong := range []bool{true, false} {
				res, err := f.h.SubmitRelearnRootFamilyRound(userCtx(userID), connect.NewRequest(relearnRequest(answer(t, r.GetRound(), wrong))))
				require.NoError(t, err)
				require.Len(t, res.Msg.GetFamilies(), len(r.GetRound().GetFamilies()))
				for _, fr := range res.Msg.GetFamilies() {
					assert.Equal(t, !wrong, fr.GetCorrect(), "family %s", fr.GetOrigin())
					assert.Empty(t, fr.GetLearnedAt(), "nothing was saved")
					assert.Empty(t, fr.GetNextReviewDate())
					assert.NotEmpty(t, fr.GetMembers())
					for _, m := range fr.GetMembers() {
						notes[m.GetWord()] = m.GetNote()
					}
				}
			}
		}
		require.NotEmpty(t, notes)
		for word, note := range notes {
			assert.Equal(t, rootFamilyMemberNotes[word], note, "Relearn feedback carries %s's note, as the Roots quiz does", word)
		}
		assert.Equal(t, logsBefore, f.count(t, `SELECT count(*) FROM root_family_logs`), "no root family log")
		assert.Equal(t, wordState, f.wordStateFingerprint(t), "no word log or exclusion")
		assert.Zero(t, f.count(t, `SELECT count(*) FROM root_family_skips`), "Relearn never excludes")
		assert.Equal(t, missed, relearnTargetOrigins(relearnStart(t, f.h, userID)), "still to relearn: nothing was recorded")
	})

	t.Run("rounds resolve on a fresh server instance; an unresolvable one is a coded error", func(t *testing.T) {
		_, fresh := f.newHandler()
		r := relearnStart(t, f.h, userID).GetRootFamilyRounds()[0]
		_, err := fresh.SubmitRelearnRootFamilyRound(userCtx(userID), connect.NewRequest(relearnRequest(answer(t, r.GetRound(), false))))
		require.NoError(t, err, "no server session is needed")

		gone := &apiv1.SubmitRelearnRootFamilyRoundRequest{
			Families: []*apiv1.RootFamilyKey{{NotebookId: rootFamilyNotebook, Origin: "glorbaroo", Language: "Latin"}},
			Groups:   []*apiv1.RootFamilyGroup{{Words: []string{"glorbify"}, Meaning: "to shine"}},
		}
		_, err = fresh.SubmitRelearnRootFamilyRound(userCtx(userID), connect.NewRequest(gone))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "Couldn't check this round.")
		assert.Contains(t, err.Error(), "(Error RLN-103)")
		assert.NotContains(t, err.Error(), "glorbaroo", "no internal detail on screen")
	})

	t.Run("answering the families correctly in the Roots quiz takes them out of Relearn", func(t *testing.T) {
		held := relearnStart(t, f.h, userID).GetRootFamilyRounds()[0]
		for _, round := range f.start(t, f.h, userID) {
			_, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(answer(t, round, false)))
			require.NoError(t, err)
		}
		assert.Empty(t, relearnStart(t, f.h, userID).GetRootFamilyRounds())

		// A round still held by an open Relearn screen is now stale.
		_, err := f.h.SubmitRelearnRootFamilyRound(userCtx(userID), connect.NewRequest(relearnRequest(answer(t, held.GetRound(), false))))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "(Error RLN-103)")
	})
}

// A lone missed family — roots-untyped's ducere: the only quizzable root of
// its notebook, no look-alikes — borrows its companion from ANOTHER notebook
// the user has played the Roots quiz on; with none played it can't be
// drilled and is counted, not dropped.
func TestRelearnRootFamily_CrossNotebookCompanion_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "relearn-root-family-borrow", "")
	require.NoError(t, err)

	// The miss is recorded through the Roots quiz's own write path (the
	// repository CreateLogs). The Roots quiz itself can only build ducere a
	// round when it is started together with another notebook; seeding it
	// directly keeps every other notebook unplayed.
	repo := bootstrap.BuildStateRepositories(f.cfg.Notebooks, f.cfg.Quiz, f.db).RootFamily
	ducere := learning.RootFamilyKey{NotebookID: "roots-untyped", Origin: "ducere", Language: "Latin"}
	_, err = repo.CreateLogs(context.Background(), []learning.RootFamilyLog{{
		UserID: userID, Key: ducere, Status: "misunderstood", Quality: 1, IntervalDays: 1, LearnedAt: time.Now().Add(-time.Hour),
	}})
	require.NoError(t, err)

	t.Run("no other notebook played: counted as undrillable", func(t *testing.T) {
		res := relearnStart(t, f.h, userID)
		assert.Empty(t, res.GetRootFamilyRounds(), "visible but unplayed notebooks lend no companion")
		assert.Equal(t, int32(1), res.GetUndrillableRootFamilies())
	})

	t.Run("no other notebook played: the Roots start reports it as unsortable", func(t *testing.T) {
		due, unsortable := untypedRootCounts(t, f.h, userID)
		assert.Zero(t, due, "a session can't ask it, so it isn't counted")
		assert.Equal(t, 1, unsortable, "shown, not dropped silently")
	})

	// Play the Roots quiz on root-families-demo (all right, so nothing there
	// is missed): it becomes a notebook the user has played.
	for _, round := range f.start(t, f.h, userID) {
		_, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(answer(t, round, false)))
		require.NoError(t, err)
	}

	t.Run("a played notebook lends the companion, named in the round", func(t *testing.T) {
		res := relearnStart(t, f.h, userID)
		assert.Zero(t, res.GetUndrillableRootFamilies())
		due, unsortable := untypedRootCounts(t, f.h, userID)
		assert.Equal(t, 1, due, "the played notebook makes it sortable in the Roots quiz too")
		assert.Zero(t, unsortable)
		require.Len(t, res.GetRootFamilyRounds(), 1)
		r := res.GetRootFamilyRounds()[0]
		require.Len(t, r.GetTargets(), 1)
		assert.Equal(t, "ducere", r.GetTargets()[0].GetOrigin())
		families := r.GetRound().GetFamilies()
		require.Len(t, families, 2)
		assert.Equal(t, "roots-untyped", families[0].GetNotebookId())
		assert.Equal(t, rootFamilyNotebook, families[1].GetNotebookId(), "the companion comes from the played notebook, not an unplayed one")
		assert.Equal(t, "Root Families (demo)", r.GetNotebookNames()[rootFamilyNotebook])
		assert.Equal(t, "Untyped roots (demo)", r.GetNotebookNames()["roots-untyped"])

		// A fresh server instance re-resolves the cross-notebook companion,
		// grades both families and writes nothing.
		logsBefore := f.count(t, `SELECT count(*) FROM root_family_logs`)
		_, fresh := f.newHandler()
		graded, err := fresh.SubmitRelearnRootFamilyRound(userCtx(userID), connect.NewRequest(relearnRequest(answer(t, r.GetRound(), false))))
		require.NoError(t, err)
		require.Len(t, graded.Msg.GetFamilies(), 2)
		for _, fr := range graded.Msg.GetFamilies() {
			assert.True(t, fr.GetCorrect(), fr.GetOrigin())
		}
		assert.Equal(t, logsBefore, f.count(t, `SELECT count(*) FROM root_family_logs`))

		// A companion that doesn't resolve fails fast with a code.
		bad := relearnRequest(answer(t, r.GetRound(), false))
		bad.Families[1] = &apiv1.RootFamilyKey{NotebookId: "no-such-notebook", Origin: families[1].GetOrigin(), Language: families[1].GetLanguage()}
		_, err = fresh.SubmitRelearnRootFamilyRound(userCtx(userID), connect.NewRequest(bad))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error RFQ-103)")
	})
}

// The user's reported shape (examples/*/relearn-companions-demo, invented
// roots): one Roots round holding three roots of the same unit, two answered
// right and one wrong — all three logs with the same learned_at. Relearn must
// not pair the missed root with the two just answered right (they would look
// re-asked while sorting) while another root is available; only when nothing
// else is left are they the last resort.
func TestRelearnRootFamily_SkipsJustCorrectCompanions_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	const nb = "relearn-companions-demo"
	key := func(origin string) *apiv1.RootFamilyKey {
		return &apiv1.RootFamilyKey{NotebookId: nb, Origin: origin, Language: "Latin"}
	}
	// The one Roots round, through the Roots quiz's own submit: brindare and
	// kelvare right, morvare wrong.
	playRound := func(t *testing.T, userID int64) {
		t.Helper()
		res, err := f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(&apiv1.SubmitRootFamilyRoundRequest{
			Families: []*apiv1.RootFamilyKey{key("brindare"), key("kelvare"), key("morvare")},
			Targets:  []*apiv1.RootFamilyKey{key("brindare"), key("kelvare"), key("morvare")},
			Groups: []*apiv1.RootFamilyGroup{
				{Words: []string{"brindable", "unbrindant"}, Meaning: "to stand"},
				{Words: []string{"kelvate", "rekelvance"}, Meaning: "to place"},
				{Words: []string{"morvish", "morvance"}, Meaning: "wrong on purpose"},
			},
		}))
		require.NoError(t, err)
		correct := map[string]bool{}
		for _, fr := range res.Msg.GetFamilies() {
			correct[fr.GetOrigin()] = fr.GetCorrect()
		}
		require.Equal(t, map[string]bool{"brindare": true, "kelvare": true, "morvare": false}, correct)
	}
	roundOf := func(t *testing.T, userID int64) []string {
		t.Helper()
		res := relearnStart(t, f.h, userID)
		require.Zero(t, res.GetUndrillableRootFamilies())
		require.Len(t, res.GetRootFamilyRounds(), 1)
		r := res.GetRootFamilyRounds()[0]
		require.Len(t, r.GetTargets(), 1)
		require.Equal(t, "morvare", r.GetTargets()[0].GetOrigin())
		var origins []string
		for _, k := range r.GetRound().GetFamilies() {
			origins = append(origins, k.GetOrigin())
		}
		return origins
	}

	t.Run("the just-correct roots are not companions while another root exists", func(t *testing.T) {
		userID, err := dbseed.SeedUser(context.Background(), f.db, "relearn-companions-a", "")
		require.NoError(t, err)
		playRound(t, userID)
		for i := 0; i < 10; i++ { // composition is random per start
			origins := roundOf(t, userID)
			assert.ElementsMatch(t, []string{"morvare", "taskare", "gendare"}, origins, "the UNIT TWO roots, not the just-correct ones")
		}
	})

	t.Run("with only the just-correct roots left, one is the last resort", func(t *testing.T) {
		userID, err := dbseed.SeedUser(context.Background(), f.db, "relearn-companions-b", "")
		require.NoError(t, err)
		playRound(t, userID)
		for _, o := range []string{"taskare", "gendare"} {
			_, err = f.h.ExcludeRootFamily(userCtx(userID), connect.NewRequest(&apiv1.ExcludeRootFamilyRequest{Key: key(o)}))
			require.NoError(t, err)
		}
		for i := 0; i < 10; i++ {
			origins := roundOf(t, userID)
			require.Len(t, origins, 2)
			assert.Contains(t, []string{"brindare", "kelvare"}, origins[1])
		}
	})
}

// A Relearn retry mixes the root answered wrong with OTHER roots than the
// ones just sorted: the round's families (passed as avoid) are companions
// only when nothing else is left. Same shape as above: brindare and kelvare
// right, morvare wrong in the Roots quiz; UNIT TWO has taskare and gendare.
func TestRelearnRootFamily_RetryMixesOtherRoots_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	const nb = "relearn-companions-demo"
	key := func(origin string) *apiv1.RootFamilyKey {
		return &apiv1.RootFamilyKey{NotebookId: nb, Origin: origin, Language: "Latin"}
	}
	play := func(t *testing.T, name string) int64 {
		t.Helper()
		userID, err := dbseed.SeedUser(context.Background(), f.db, name, "")
		require.NoError(t, err)
		_, err = f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(&apiv1.SubmitRootFamilyRoundRequest{
			Families: []*apiv1.RootFamilyKey{key("brindare"), key("kelvare"), key("morvare")},
			Targets:  []*apiv1.RootFamilyKey{key("brindare"), key("kelvare"), key("morvare")},
			Groups: []*apiv1.RootFamilyGroup{
				{Words: []string{"brindable", "unbrindant"}, Meaning: "to stand"},
				{Words: []string{"kelvate", "rekelvance"}, Meaning: "to place"},
				{Words: []string{"morvish", "morvance"}, Meaning: "wrong on purpose"},
			},
		}))
		require.NoError(t, err)
		return userID
	}
	retry := func(userID int64, avoid ...string) (*apiv1.RetryRelearnRootFamiliesResponse, error) {
		req := &apiv1.RetryRelearnRootFamiliesRequest{Targets: []*apiv1.RootFamilyKey{key("morvare")}, WindowHours: 24}
		for _, o := range avoid {
			req.Avoid = append(req.Avoid, key(o))
		}
		res, err := f.h.RetryRelearnRootFamilies(userCtx(userID), connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	originsOf := func(t *testing.T, res *apiv1.RetryRelearnRootFamiliesResponse) []string {
		t.Helper()
		require.Len(t, res.GetRounds(), 1)
		r := res.GetRounds()[0]
		require.Len(t, r.GetTargets(), 1)
		require.Equal(t, "morvare", r.GetTargets()[0].GetOrigin())
		var origins []string
		for _, k := range r.GetRound().GetFamilies() {
			origins = append(origins, k.GetOrigin())
		}
		return origins
	}

	t.Run("a root just sorted is swapped for another root", func(t *testing.T) {
		userID := play(t, "relearn-retry-fresh")
		for shown, fresh := range map[string]string{"taskare": "gendare", "gendare": "taskare"} {
			for i := 0; i < 10; i++ { // composition is random per call
				res, err := retry(userID, "morvare", shown)
				require.NoError(t, err)
				assert.Equal(t, []string{"morvare", fresh}, originsOf(t, res), "avoiding %s", shown)
			}
		}
	})

	t.Run("with nothing else left, a root just sorted is the last resort", func(t *testing.T) {
		userID := play(t, "relearn-retry-last-resort")
		_, err := f.h.ExcludeRootFamily(userCtx(userID), connect.NewRequest(&apiv1.ExcludeRootFamilyRequest{Key: key("gendare")}))
		require.NoError(t, err)
		for i := 0; i < 10; i++ {
			res, err := retry(userID, "morvare", "taskare")
			require.NoError(t, err)
			origins := originsOf(t, res)
			require.Len(t, origins, 2, "one last-resort companion")
			assert.Contains(t, []string{"taskare", "brindare", "kelvare"}, origins[1])
		}
	})

	t.Run("a target no longer missed is RLN-103", func(t *testing.T) {
		userID := play(t, "relearn-retry-gone")
		_, err := f.h.RetryRelearnRootFamilies(userCtx(userID), connect.NewRequest(&apiv1.RetryRelearnRootFamiliesRequest{
			Targets: []*apiv1.RootFamilyKey{key("brindare")}, WindowHours: 24,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error RLN-103)")
	})
}

func relearnStartHours(t *testing.T, h *QuizHandler, userID int64, hours int32) *apiv1.StartRelearnQuizResponse {
	t.Helper()
	res, err := h.StartRelearnQuiz(userCtx(userID), connect.NewRequest(&apiv1.StartRelearnQuizRequest{WindowHours: hours}))
	require.NoError(t, err)
	return res.Msg
}

// The look-back window is one value for words and root families: a miss
// 13 hours ago is outside the default 12-hour window and inside a 24-hour
// one. The misses are written through the real quiz handlers, then moved
// 13 hours back in the database (the time that passed).
func TestRelearn_WindowAppliesToWordsAndRootFamilies_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "relearn-window", "")
	require.NoError(t, err)

	// A word missed in the Standard quiz (the mock grader marks "wrong…").
	start, err := f.h.StartQuiz(userCtx(userID), connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: []string{rootFamilyNotebook}, IncludeUnstudied: true}))
	require.NoError(t, err)
	require.NotEmpty(t, start.Msg.GetFlashcards())
	_, err = f.h.SubmitAnswer(userCtx(userID), connect.NewRequest(&apiv1.SubmitAnswerRequest{NoteId: start.Msg.GetFlashcards()[0].GetNoteId(), Answer: "wrong on purpose", ResponseTimeMs: 1000}))
	require.NoError(t, err)

	// A root family missed in the Roots quiz: plimtor named wrong.
	key := func(origin, lang string) *apiv1.RootFamilyKey {
		return &apiv1.RootFamilyKey{NotebookId: rootFamilyNotebook, Origin: origin, Language: lang}
	}
	_, err = f.h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(&apiv1.SubmitRootFamilyRoundRequest{
		Families: []*apiv1.RootFamilyKey{key("plimtor", "Greek"), key("skarvus", "Latin")},
		Targets:  []*apiv1.RootFamilyKey{key("plimtor", "Greek"), key("skarvus", "Latin")},
		Groups: []*apiv1.RootFamilyGroup{
			{Words: []string{"plimtic", "plimtomania"}, Meaning: "wrong on purpose"},
			{Words: []string{"skarvid", "unskarvable"}, Meaning: "to be afraid"},
		},
	}))
	require.NoError(t, err)

	now := relearnStartHours(t, f.h, userID, 0)
	require.Len(t, now.GetCards(), 1, "the fresh word miss is in the default window")
	require.Equal(t, []string{"plimtor"}, relearnTargetOrigins(now), "the fresh root family miss is in the default window")

	_, err = f.db.Exec(`UPDATE learning_logs SET learned_at = learned_at - interval '13 hours' WHERE user_id = $1`, userID)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE root_family_logs SET learned_at = learned_at - interval '13 hours' WHERE user_id = $1`, userID)
	require.NoError(t, err)

	def := relearnStartHours(t, f.h, userID, 0)
	assert.Empty(t, def.GetCards(), "a word missed 13h ago is outside the default 12h window")
	assert.Empty(t, def.GetRootFamilyRounds(), "a root family missed 13h ago is outside the default 12h window")
	assert.Zero(t, def.GetUndrillableRootFamilies())

	day := relearnStartHours(t, f.h, userID, 24)
	assert.Len(t, day.GetCards(), 1, "the word is inside a 24h window")
	assert.Equal(t, []string{"plimtor"}, relearnTargetOrigins(day), "the root family is inside a 24h window")

	// The submit's "still missed" check uses the max window, so the round
	// shown for 24h is still accepted.
	_, err = f.h.SubmitRelearnRootFamilyRound(userCtx(userID), connect.NewRequest(relearnRequest(answer(t, day.GetRootFamilyRounds()[0].GetRound(), false))))
	require.NoError(t, err)
}

// untypedRootCounts is roots-untyped's due and unsortable family counts on the
// Roots start screen.
func untypedRootCounts(t *testing.T, h *QuizHandler, userID int64) (int, int) {
	t.Helper()
	res, err := h.GetRootFamilyOptions(userCtx(userID), connect.NewRequest(&apiv1.GetRootFamilyOptionsRequest{}))
	require.NoError(t, err)
	for _, n := range res.Msg.GetNotebooks() {
		if n.GetNotebookId() == "roots-untyped" {
			return int(n.GetDueFamilyCount()), int(n.GetUnsortableFamilyCount())
		}
	}
	require.Fail(t, "roots-untyped is not on the Roots start screen")
	return 0, 0
}
