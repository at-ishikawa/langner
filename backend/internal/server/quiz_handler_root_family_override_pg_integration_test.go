package server

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/dbseed"
)

// Mark as correct / incorrect on Roots quiz results, end to end against
// Postgres with the example notebooks (config.example.yml): only the meaning
// verdict of the one marked row changes, the sort never does, the schedule is
// recomputed, Relearn follows, Undo restores, and a foreign / older / unknown
// attempt fails with a code and changes nothing.

type rootFamilyLogRow struct {
	ID              int64  `db:"id"`
	Origin          string `db:"origin"`
	Status          string `db:"status"`
	SortedCorrectly bool   `db:"sorted_correctly"`
	MeaningCorrect  bool   `db:"meaning_correct"`
	MeaningAnswer   string `db:"meaning_answer"`
	Quality         int    `db:"quality"`
	IntervalDays    int    `db:"interval_days"`
}

func (f rootFamilyFixture) rootFamilyRows(t *testing.T) []rootFamilyLogRow {
	t.Helper()
	var rows []rootFamilyLogRow
	require.NoError(t, f.db.Select(&rows, `SELECT id, origin, status, sorted_correctly, meaning_correct, meaning_answer, quality, interval_days FROM root_family_logs ORDER BY id`))
	return rows
}

// submitPlimtorSkarvus submits one round of plimtor + skarvus with plimtor's
// meaning wrong; swapSort also misplaces one word of each. targets are the
// origins the round counts (both when none are given: both are due for a
// fresh user).
func submitPlimtorSkarvus(t *testing.T, h *QuizHandler, userID int64, swapSort bool, targets ...string) *apiv1.SubmitRootFamilyRoundResponse {
	t.Helper()
	keys := map[string]*apiv1.RootFamilyKey{
		"plimtor": {NotebookId: rootFamilyNotebook, Origin: "plimtor", Language: "Greek"},
		"skarvus": {NotebookId: rootFamilyNotebook, Origin: "skarvus", Language: "Latin"},
	}
	if len(targets) == 0 {
		targets = []string{"plimtor", "skarvus"}
	}
	var targetKeys []*apiv1.RootFamilyKey
	for _, o := range targets {
		targetKeys = append(targetKeys, keys[o])
	}
	plimtor := []string{"plimtic", "plimtomania"}
	skarvus := []string{"skarvid", "unskarvable"}
	if swapSort {
		plimtor[0], skarvus[0] = skarvus[0], plimtor[0]
	}
	res, err := h.SubmitRootFamilyRound(userCtx(userID), connect.NewRequest(&apiv1.SubmitRootFamilyRoundRequest{
		Families: []*apiv1.RootFamilyKey{
			{NotebookId: rootFamilyNotebook, Origin: "plimtor", Language: "Greek"},
			{NotebookId: rootFamilyNotebook, Origin: "skarvus", Language: "Latin"},
		},
		Targets: targetKeys,
		Groups: []*apiv1.RootFamilyGroup{
			{Words: plimtor, Meaning: "wrong on purpose"},
			{Words: skarvus, Meaning: "to be afraid"},
		},
	}))
	require.NoError(t, err)
	require.Len(t, res.Msg.GetFamilies(), 2)
	require.Equal(t, "plimtor", res.Msg.GetFamilies()[0].GetOrigin())
	require.NotZero(t, res.Msg.GetFamilies()[0].GetAttemptId())
	return res.Msg
}

func TestRootFamilyOverride_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)

	t.Run("mark correct flips only the meaning of that row; Relearn follows; undo restores", func(t *testing.T) {
		userID, err := dbseed.SeedUser(context.Background(), f.db, "rf-override-a", "")
		require.NoError(t, err)
		sub := submitPlimtorSkarvus(t, f.h, userID, false)
		plimtor := sub.GetFamilies()[0]
		require.True(t, plimtor.GetSortedCorrectly())
		require.False(t, plimtor.GetMeaningCorrect())
		assert.Equal(t, []string{"plimtor"}, relearnTargetOrigins(relearnStart(t, f.h, userID)))
		before := f.rootFamilyRows(t)
		require.Equal(t, plimtor.GetAttemptId(), before[len(before)-2].ID, "attempt_id is the saved row's id")

		marked, err := f.h.OverrideRootFamilyMeaning(userCtx(userID), connect.NewRequest(&apiv1.OverrideRootFamilyMeaningRequest{AttemptId: plimtor.GetAttemptId(), MarkCorrect: true}))
		require.NoError(t, err)
		assert.True(t, marked.Msg.GetMeaningCorrect())
		assert.True(t, marked.Msg.GetSortedCorrectly())
		assert.True(t, marked.Msg.GetCorrect())
		assert.NotEmpty(t, marked.Msg.GetNextReviewDate())

		after := f.rootFamilyRows(t)
		require.Len(t, after, len(before))
		for i := range before {
			if before[i].ID != plimtor.GetAttemptId() {
				assert.Equal(t, before[i], after[i], "other rows are untouched")
				continue
			}
			row := after[i]
			assert.True(t, row.MeaningCorrect)
			assert.True(t, row.SortedCorrectly, "the sort is never flipped")
			assert.Equal(t, "understood", row.Status)
			assert.Equal(t, 4, row.Quality)
			assert.Equal(t, before[i].MeaningAnswer, row.MeaningAnswer)
			assert.Equal(t, before[i].Status, marked.Msg.GetOriginal().GetStatus())
			assert.Equal(t, int32(before[i].IntervalDays), marked.Msg.GetOriginal().GetIntervalDays())
		}
		assert.Empty(t, relearnStart(t, f.h, userID).GetRootFamilyRounds(), "answered right now: out of Relearn")

		undo, err := f.h.UndoRootFamilyOverride(userCtx(userID), connect.NewRequest(&apiv1.UndoRootFamilyOverrideRequest{AttemptId: plimtor.GetAttemptId(), Original: marked.Msg.GetOriginal()}))
		require.NoError(t, err)
		assert.False(t, undo.Msg.GetMeaningCorrect())
		assert.False(t, undo.Msg.GetCorrect())
		assert.Equal(t, before, f.rootFamilyRows(t), "undo restores the row exactly")
		assert.Equal(t, []string{"plimtor"}, relearnTargetOrigins(relearnStart(t, f.h, userID)))
	})

	t.Run("with the sort wrong, the family stays wrong and in Relearn", func(t *testing.T) {
		userID, err := dbseed.SeedUser(context.Background(), f.db, "rf-override-b", "")
		require.NoError(t, err)
		sub := submitPlimtorSkarvus(t, f.h, userID, true)
		plimtor := sub.GetFamilies()[0]
		require.False(t, plimtor.GetSortedCorrectly())
		marked, err := f.h.OverrideRootFamilyMeaning(userCtx(userID), connect.NewRequest(&apiv1.OverrideRootFamilyMeaningRequest{AttemptId: plimtor.GetAttemptId(), MarkCorrect: true}))
		require.NoError(t, err)
		assert.True(t, marked.Msg.GetMeaningCorrect())
		assert.False(t, marked.Msg.GetSortedCorrectly())
		assert.False(t, marked.Msg.GetCorrect())
		var status string
		var sorted bool
		require.NoError(t, f.db.QueryRow(`SELECT status, sorted_correctly FROM root_family_logs WHERE id = $1`, plimtor.GetAttemptId()).Scan(&status, &sorted))
		assert.Equal(t, "misunderstood", status)
		assert.False(t, sorted)
		assert.Contains(t, relearnTargetOrigins(relearnStart(t, f.h, userID)), "plimtor")
	})

	t.Run("another user's, an older and an unknown attempt fail with a code and change nothing", func(t *testing.T) {
		owner, err := dbseed.SeedUser(context.Background(), f.db, "rf-override-c", "")
		require.NoError(t, err)
		other, err := dbseed.SeedUser(context.Background(), f.db, "rf-override-d", "")
		require.NoError(t, err)
		first := submitPlimtorSkarvus(t, f.h, owner, false).GetFamilies()[0].GetAttemptId()

		before := f.rootFamilyRows(t)
		_, err = f.h.OverrideRootFamilyMeaning(userCtx(other), connect.NewRequest(&apiv1.OverrideRootFamilyMeaningRequest{AttemptId: first, MarkCorrect: true}))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error RFQ-114)")
		_, err = f.h.OverrideRootFamilyMeaning(userCtx(owner), connect.NewRequest(&apiv1.OverrideRootFamilyMeaningRequest{AttemptId: 987654321, MarkCorrect: true}))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error RFQ-114)")
		assert.Equal(t, before, f.rootFamilyRows(t))

		submitPlimtorSkarvus(t, f.h, owner, false, "plimtor") // plimtor (still due) answered again
		before = f.rootFamilyRows(t)
		_, err = f.h.OverrideRootFamilyMeaning(userCtx(owner), connect.NewRequest(&apiv1.OverrideRootFamilyMeaningRequest{AttemptId: first, MarkCorrect: true}))
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "(Error RFQ-115)")
		assert.Equal(t, before, f.rootFamilyRows(t))
	})
}
