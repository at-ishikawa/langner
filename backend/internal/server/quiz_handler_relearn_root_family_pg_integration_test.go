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
				}
			}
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
	require.NoError(t, repo.CreateLogs(context.Background(), []learning.RootFamilyLog{{
		UserID: userID, Key: ducere, Status: "misunderstood", Quality: 1, IntervalDays: 1, LearnedAt: time.Now().Add(-time.Hour),
	}}))

	t.Run("no other notebook played: counted as undrillable", func(t *testing.T) {
		res := relearnStart(t, f.h, userID)
		assert.Empty(t, res.GetRootFamilyRounds(), "visible but unplayed notebooks lend no companion")
		assert.Equal(t, int32(1), res.GetUndrillableRootFamilies())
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
