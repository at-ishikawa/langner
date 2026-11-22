package quiz

import (
	"context"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// overrideFixture submits one Roots round of plimtor + skarvus (same unit of
// the demo notebook) with plimtor's meaning answered wrong; sortWrong also
// swaps a word between the two groups, so neither family is sorted right.
func overrideFixture(t *testing.T, sortWrong bool) (*Service, *fakeRootFamilyRepo, RootFamilyRoundResult) {
	t.Helper()
	repo := &fakeRootFamilyRepo{}
	svc := newRootFamilyService(t, mock.NewClient(), repo)
	round := RootFamilyRound{
		Families: []learning.RootFamilyKey{demoKey(t, svc, "plimtor"), demoKey(t, svc, "skarvus")},
		Words:    []string{"plimtic", "plimtomania", "skarvid", "unskarvable"},
	}
	round.Targets = round.Families
	sub := sortRound(t, svc, round, func(f RootFamily) string {
		if f.Origin == "plimtor" {
			return "wrong on purpose"
		}
		return f.Meaning
	})
	if sortWrong {
		sub.Groups[0].Words[0], sub.Groups[1].Words[0] = sub.Groups[1].Words[0], sub.Groups[0].Words[0]
	}
	res, err := svc.SubmitRootFamilyRound(context.Background(), 0, sub)
	require.NoError(t, err)
	require.Len(t, res.Families, 2)
	require.Equal(t, "plimtor", res.Families[0].Family.Origin)
	require.False(t, res.Families[0].MeaningCorrect)
	require.NotZero(t, res.Families[0].AttemptID, "submit returns the saved row id")
	require.NotEqual(t, res.Families[0].AttemptID, res.Families[1].AttemptID)
	return svc, repo, res
}

func TestOverrideRootFamilyMeaning(t *testing.T) {
	ctx := context.Background()

	t.Run("marking a wrong meaning correct rewrites only that row, keeps the sort, recomputes the interval", func(t *testing.T) {
		svc, repo, res := overrideFixture(t, false)
		before := append([]learning.RootFamilyLog(nil), repo.logs...)
		id := res.Families[0].AttemptID

		got, err := svc.OverrideRootFamilyMeaning(ctx, 0, id, true)
		require.NoError(t, err)
		assert.True(t, got.SortedCorrectly)
		assert.True(t, got.MeaningCorrect)
		assert.True(t, got.Correct)
		assert.Equal(t, learning.RootFamilyLogValues{MeaningCorrect: false, Status: "misunderstood", Quality: 1, IntervalDays: before[0].IntervalDays}, got.Original)

		row := repo.logs[0]
		calculator, err := svc.rootFamilyCalculator(ctx, 0)
		require.NoError(t, err)
		wantInterval := rootFamilyInterval(calculator, nil, notebook.LearnedStatusUnderstood, int(notebook.QualityCorrect), row.LearnedAt)
		assert.Equal(t, "understood", row.Status)
		assert.Equal(t, int(notebook.QualityCorrect), row.Quality)
		assert.Equal(t, wantInterval, row.IntervalDays, "the interval follows the correct verdict")
		assert.True(t, row.SortedCorrectly, "the sort verdict is never flipped")
		assert.Equal(t, before[0].MeaningAnswer, row.MeaningAnswer)
		assert.Equal(t, before[1], repo.logs[1], "the other family's row is untouched")
		assert.Equal(t, savedAttempt(&learning.LearningLog{LearnedAt: row.LearnedAt, IntervalDays: wantInterval}).NextReviewDate, got.NextReviewDate)

		// Answered right now, the family is no longer missed: out of Relearn.
		relearn, err := svc.LoadRelearnRootFamilies(ctx, 0, time.Now().Add(-24*time.Hour), rand.New(rand.NewSource(1)))
		require.NoError(t, err)
		assert.Empty(t, relearnTargets(relearn.Rounds))

		t.Run("undo restores the original values", func(t *testing.T) {
			back, err := svc.UndoRootFamilyOverride(ctx, 0, id, got.Original)
			require.NoError(t, err)
			assert.False(t, back.MeaningCorrect)
			assert.False(t, back.Correct)
			assert.Equal(t, before, repo.logs)
			relearn, err := svc.LoadRelearnRootFamilies(ctx, 0, time.Now().Add(-24*time.Hour), rand.New(rand.NewSource(1)))
			require.NoError(t, err)
			assert.Equal(t, []string{"plimtor"}, relearnTargets(relearn.Rounds), "missed again after the undo")
		})
	})

	t.Run("with the sort wrong, a correct meaning leaves the family wrong and in Relearn", func(t *testing.T) {
		svc, repo, res := overrideFixture(t, true)
		require.False(t, res.Families[0].SortedCorrectly)
		got, err := svc.OverrideRootFamilyMeaning(ctx, 0, res.Families[0].AttemptID, true)
		require.NoError(t, err)
		assert.False(t, got.SortedCorrectly)
		assert.True(t, got.MeaningCorrect)
		assert.False(t, got.Correct, "overall stays wrong: the sort was wrong")
		assert.Equal(t, "misunderstood", repo.logs[0].Status)
		assert.False(t, repo.logs[0].SortedCorrectly)
		relearn, err := svc.LoadRelearnRootFamilies(ctx, 0, time.Now().Add(-24*time.Hour), rand.New(rand.NewSource(1)))
		require.NoError(t, err)
		assert.Contains(t, relearnTargets(relearn.Rounds), "plimtor")
	})

	t.Run("marking a right meaning incorrect makes the family wrong", func(t *testing.T) {
		svc, repo, res := overrideFixture(t, false)
		got, err := svc.OverrideRootFamilyMeaning(ctx, 0, res.Families[1].AttemptID, false)
		require.NoError(t, err)
		assert.False(t, got.MeaningCorrect)
		assert.False(t, got.Correct)
		assert.True(t, got.SortedCorrectly)
		assert.Equal(t, "misunderstood", repo.logs[1].Status)
		assert.Equal(t, int(notebook.QualityWrong), repo.logs[1].Quality)
	})

	t.Run("unknown, foreign and older attempts fail with a code and change nothing", func(t *testing.T) {
		svc, repo, res := overrideFixture(t, false)
		id := res.Families[0].AttemptID

		_, err := svc.OverrideRootFamilyMeaning(ctx, 0, 9999, true)
		assert.Equal(t, apperr.RootFamilyAttemptNotFound, apperr.CodeOf(err), "unknown id")
		_, err = svc.OverrideRootFamilyMeaning(ctx, 99, id, true)
		assert.Equal(t, apperr.RootFamilyAttemptNotFound, apperr.CodeOf(err), "another user's id")

		// Answer the family again: the first attempt is no longer the newest.
		repo.logs = append(repo.logs, learning.RootFamilyLog{ID: 100, UserID: 0, Key: repo.logs[0].Key, Status: "misunderstood", Quality: 1, IntervalDays: 1, LearnedAt: time.Now()})
		before := append([]learning.RootFamilyLog(nil), repo.logs...)
		_, err = svc.OverrideRootFamilyMeaning(ctx, 0, id, true)
		assert.Equal(t, apperr.RootFamilyAttemptNotLatest, apperr.CodeOf(err))
		_, err = svc.UndoRootFamilyOverride(ctx, 0, id, learning.RootFamilyLogValues{Status: "misunderstood", Quality: 1, IntervalDays: 1})
		assert.Equal(t, apperr.RootFamilyAttemptNotLatest, apperr.CodeOf(err))
		assert.Equal(t, before, repo.logs)
	})

	t.Run("an undo with impossible values is RFQ-117", func(t *testing.T) {
		svc, _, res := overrideFixture(t, false)
		for _, v := range []learning.RootFamilyLogValues{
			{Status: "excluded", Quality: 1}, {Status: "understood", Quality: 9}, {Status: "understood", Quality: 4, IntervalDays: -1},
		} {
			_, err := svc.UndoRootFamilyOverride(ctx, 0, res.Families[0].AttemptID, v)
			assert.Equal(t, apperr.RootFamilyUndoInvalid, apperr.CodeOf(err), "%+v", v)
		}
	})
}
