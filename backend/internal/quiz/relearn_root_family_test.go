package quiz

import (
	"context"
	"math/rand"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// demoKey is the key of a root family of the root-families-demo example
// notebook.
func demoKey(t *testing.T, svc *Service, origin string) learning.RootFamilyKey {
	t.Helper()
	catalog, err := svc.loadRootFamilyCatalog(0)
	require.NoError(t, err)
	for _, f := range catalog.families {
		if f.Key.NotebookID == rootFamilyDemoID && f.Origin == origin {
			return f.Key
		}
	}
	require.Failf(t, "no such demo family", "%s", origin)
	return learning.RootFamilyKey{}
}

func rfLog(userID int64, key learning.RootFamilyKey, status string, at time.Time) learning.RootFamilyLog {
	return learning.RootFamilyLog{UserID: userID, Key: key, Status: status, Quality: 1, IntervalDays: 1, LearnedAt: at}
}

func relearnTargets(rounds []RelearnRootFamilyRound) []string {
	var out []string
	for _, r := range rounds {
		for _, k := range r.Targets {
			out = append(out, k.Origin)
		}
	}
	sort.Strings(out)
	return out
}

func TestLoadRelearnRootFamilies_PoolSelection(t *testing.T) {
	now := time.Now()
	window := now.Add(-24 * time.Hour)
	const user, otherUser = int64(7), int64(8)

	tests := []struct {
		name string
		// logs per origin, oldest first (the fake returns them newest first)
		logs     func(key func(string) learning.RootFamilyKey) []learning.RootFamilyLog
		excluded []string
		want     []string
	}{
		{
			name: "newest log incorrect inside the window is included",
			logs: func(key func(string) learning.RootFamilyKey) []learning.RootFamilyLog {
				return []learning.RootFamilyLog{rfLog(user, key("plimtor"), "understood", now.Add(-3*time.Hour)), rfLog(user, key("plimtor"), "misunderstood", now.Add(-time.Hour))}
			},
			want: []string{"plimtor"},
		},
		{
			name: "a newer correct log takes the family out",
			logs: func(key func(string) learning.RootFamilyKey) []learning.RootFamilyLog {
				return []learning.RootFamilyLog{rfLog(user, key("plimtor"), "misunderstood", now.Add(-3*time.Hour)), rfLog(user, key("plimtor"), "understood", now.Add(-time.Hour))}
			},
		},
		{
			name: "an incorrect log older than the window is out",
			logs: func(key func(string) learning.RootFamilyKey) []learning.RootFamilyLog {
				return []learning.RootFamilyLog{rfLog(user, key("plimtor"), "misunderstood", now.Add(-48*time.Hour))}
			},
		},
		{
			name: "an excluded family is out",
			logs: func(key func(string) learning.RootFamilyKey) []learning.RootFamilyLog {
				return []learning.RootFamilyLog{rfLog(user, key("plimtor"), "misunderstood", now.Add(-time.Hour)), rfLog(user, key("glorbare"), "misunderstood", now.Add(-time.Hour))}
			},
			excluded: []string{"plimtor"},
			want:     []string{"glorbare"},
		},
		{
			name: "another user's misses are ignored",
			logs: func(key func(string) learning.RootFamilyKey) []learning.RootFamilyLog {
				return []learning.RootFamilyLog{rfLog(otherUser, key("plimtor"), "misunderstood", now.Add(-time.Hour))}
			},
		},
		{
			name: "several missed families are all re-drilled",
			logs: func(key func(string) learning.RootFamilyKey) []learning.RootFamilyLog {
				return []learning.RootFamilyLog{
					rfLog(user, key("glorbare"), "misunderstood", now.Add(-time.Hour)),
					rfLog(user, key("vexanare"), "misunderstood", now.Add(-time.Hour)),
					rfLog(user, key("skarvus"), "misunderstood", now.Add(-time.Hour)),
				}
			},
			want: []string{"glorbare", "skarvus", "vexanare"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRootFamilyRepo{}
			svc := newRootFamilyService(t, mock.NewClient(), repo)
			key := func(origin string) learning.RootFamilyKey { return demoKey(t, svc, origin) }
			repo.logs = tt.logs(key)
			for _, origin := range tt.excluded {
				require.NoError(t, repo.Skip(context.Background(), user, key(origin), now))
			}
			got, err := svc.LoadRelearnRootFamilies(context.Background(), user, window, rand.New(rand.NewSource(1)))
			require.NoError(t, err)
			assert.Equal(t, tt.want, relearnTargets(got.Rounds))
			assert.Empty(t, got.Undrillable)
		})
	}
}

func TestRelearnMissedFamily_OrderIndependent(t *testing.T) {
	now := time.Now()
	logs := []notebook.LearningRecord{
		{Status: notebook.LearnedStatusUnderstood, LearnedAt: notebook.NewDate(now.Add(-5 * time.Hour))},
		{Status: notebook.LearnedStatusMisunderstood, LearnedAt: notebook.NewDate(now.Add(-time.Hour))},
	}
	assert.True(t, relearnMissedFamily(logs, now.Add(-24*time.Hour)), "the newest log decides, whatever the slice order")
	assert.False(t, relearnMissedFamily(nil, now.Add(-24*time.Hour)))
}

func TestLoadRelearnRootFamilies_RoundComposition(t *testing.T) {
	now := time.Now()
	repo := &fakeRootFamilyRepo{}
	svc := newRootFamilyService(t, mock.NewClient(), repo)
	catalog, err := svc.loadRootFamilyCatalog(0)
	require.NoError(t, err)

	t.Run("a single missed family gets a same-section companion that is not a target", func(t *testing.T) {
		repo.logs = []learning.RootFamilyLog{rfLog(0, demoKey(t, svc, "plimtor"), "misunderstood", now.Add(-time.Hour))}
		for seed := int64(0); seed < 20; seed++ {
			got, err := svc.LoadRelearnRootFamilies(context.Background(), 0, now.Add(-24*time.Hour), rand.New(rand.NewSource(seed)))
			require.NoError(t, err)
			require.Len(t, got.Rounds, 1)
			r := got.Rounds[0]
			assert.Equal(t, []string{"plimtor"}, relearnTargets(got.Rounds))
			require.Len(t, r.Round.Families, 2, "plimtor + its same-unit companion skarvus")
			assert.Equal(t, "skarvus", r.Round.Families[1].Origin)
		}
	})

	t.Run("several missed families share rounds of 2-3 families, 2-4 words each, every miss a target once", func(t *testing.T) {
		repo.logs = nil
		for _, o := range []string{"glorbare", "vexanare", "plimtor", "skarvus"} {
			repo.logs = append(repo.logs, rfLog(0, demoKey(t, svc, o), "misunderstood", now.Add(-time.Hour)))
		}
		for seed := int64(0); seed < 20; seed++ {
			got, err := svc.LoadRelearnRootFamilies(context.Background(), 0, now.Add(-24*time.Hour), rand.New(rand.NewSource(seed)))
			require.NoError(t, err)
			assert.Equal(t, []string{"glorbare", "plimtor", "skarvus", "vexanare"}, relearnTargets(got.Rounds))
			for _, r := range got.Rounds {
				assert.GreaterOrEqual(t, len(r.Round.Families), 2)
				assert.LessOrEqual(t, len(r.Round.Families), 3)
				assert.Equal(t, len(r.Round.Families), len(r.Targets), "every family here was missed")
				for _, k := range r.Round.Families {
					f, ok := catalog.find(k)
					require.True(t, ok)
					n := 0
					for _, w := range r.Round.Words {
						for _, m := range f.Members {
							if m.Word == w {
								n++
							}
						}
					}
					assert.GreaterOrEqual(t, n, 2, "family %s", k.Origin)
					assert.LessOrEqual(t, n, 4, "family %s", k.Origin)
				}
			}
		}
	})

	t.Run("without a companion or look-alikes a miss falls back to any notebook family, else is reported", func(t *testing.T) {
		var plimtor, glorbare RootFamily
		for _, f := range catalog.families {
			switch f.Origin {
			case "plimtor":
				plimtor = f
			case "glorbare":
				glorbare = f
				glorbare.LookAlikes = nil
			}
		}
		missed := map[string]bool{plimtor.Key.Canonical(): true}
		got := composeRelearnRootFamilyRounds([]RootFamily{plimtor, glorbare}, missed, rand.New(rand.NewSource(1)))
		require.Len(t, got.Rounds, 1, "different unit, unlike spelling: only the fallback pairs them")
		assert.Equal(t, []learning.RootFamilyKey{plimtor.Key}, got.Rounds[0].Targets)
		assert.Len(t, got.Rounds[0].Round.Families, 2)

		alone := composeRelearnRootFamilyRounds([]RootFamily{plimtor}, missed, rand.New(rand.NewSource(1)))
		assert.Empty(t, alone.Rounds)
		assert.Equal(t, []learning.RootFamilyKey{plimtor.Key}, alone.Undrillable, "reported, not dropped silently")
	})

	t.Run("no database: no root families and no error", func(t *testing.T) {
		noDB := newRootFamilyService(t, mock.NewClient(), nil)
		got, err := noDB.LoadRelearnRootFamilies(context.Background(), 0, now.Add(-24*time.Hour), rand.New(rand.NewSource(1)))
		require.NoError(t, err)
		assert.Empty(t, got.Rounds)
	})
}

func TestSubmitRelearnRootFamilyRound_PersistsNothing(t *testing.T) {
	now := time.Now()
	window := now.Add(-24 * time.Hour)
	repo := &fakeRootFamilyRepo{}
	svc := newRootFamilyService(t, mock.NewClient(), repo)
	repo.logs = []learning.RootFamilyLog{rfLog(0, demoKey(t, svc, "plimtor"), "misunderstood", now.Add(-time.Hour))}
	got, err := svc.LoadRelearnRootFamilies(context.Background(), 0, window, rand.New(rand.NewSource(1)))
	require.NoError(t, err)
	require.Len(t, got.Rounds, 1)
	round := got.Rounds[0].Round
	seeded := len(repo.logs)

	t.Run("a right answer is graded correct and writes nothing", func(t *testing.T) {
		res, err := svc.SubmitRelearnRootFamilyRound(context.Background(), 0, sortRound(t, svc, round, func(f RootFamily) string { return f.Meaning }), window)
		require.NoError(t, err)
		require.Len(t, res.Families, len(round.Families))
		for _, r := range res.Families {
			assert.True(t, r.Correct, r.Family.Origin)
			assert.Empty(t, r.LearnedAt)
			assert.Empty(t, r.NextReviewDate)
		}
		assert.Len(t, repo.logs, seeded)
	})

	t.Run("a wrong answer is graded wrong and writes nothing", func(t *testing.T) {
		res, err := svc.SubmitRelearnRootFamilyRound(context.Background(), 0, sortRound(t, svc, round, func(RootFamily) string { return "" }), window)
		require.NoError(t, err)
		for _, r := range res.Families {
			assert.False(t, r.Correct, r.Family.Origin)
		}
		assert.Len(t, repo.logs, seeded)
	})

	t.Run("a round none of whose families is still missed is stale (RLN-103)", func(t *testing.T) {
		repo.logs = append(repo.logs, rfLog(0, demoKey(t, svc, "plimtor"), "understood", now))
		_, err := svc.SubmitRelearnRootFamilyRound(context.Background(), 0, sortRound(t, svc, round, func(f RootFamily) string { return f.Meaning }), window)
		require.Error(t, err)
		assert.Equal(t, apperr.RelearnRootFamilyGone, apperr.CodeOf(err))
	})

	t.Run("no database is RFQ-112", func(t *testing.T) {
		noDB := newRootFamilyService(t, mock.NewClient(), nil)
		_, err := noDB.SubmitRelearnRootFamilyRound(context.Background(), 0, RootFamilySubmission{Families: round.Families}, window)
		assert.Equal(t, apperr.RootFamilyNoDatabase, apperr.CodeOf(err))
	})
}
