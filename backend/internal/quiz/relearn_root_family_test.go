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
		got := composeRelearnRootFamilyRounds([]RootFamily{plimtor, glorbare}, missed, nil, rand.New(rand.NewSource(1)))
		require.Len(t, got.Rounds, 1, "different unit, unlike spelling: only the fallback pairs them")
		assert.Equal(t, []learning.RootFamilyKey{plimtor.Key}, got.Rounds[0].Targets)
		assert.Len(t, got.Rounds[0].Round.Families, 2)

		alone := composeRelearnRootFamilyRounds([]RootFamily{plimtor}, missed, nil, rand.New(rand.NewSource(1)))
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

// catalogFamily is a root family of the example notebooks (config.example.yml).
func catalogFamily(t *testing.T, svc *Service, notebookID, origin string) RootFamily {
	t.Helper()
	catalog, err := svc.loadRootFamilyCatalog(0)
	require.NoError(t, err)
	for _, f := range catalog.families {
		if f.Key.NotebookID == notebookID && f.Origin == origin {
			return f
		}
	}
	require.Failf(t, "no such example family", "%s/%s", notebookID, origin)
	return RootFamily{}
}

func roundOrigins(r RelearnRootFamilyRound) []string {
	var out []string
	for _, k := range r.Round.Families {
		out = append(out, k.NotebookID+"/"+k.Origin)
	}
	return out
}

// The companion of a missed family is chosen from the same unit, else the
// same notebook, else another played notebook — look-alikes or not.
// The examples: roots-untyped has ONE quizzable family (ducere) and no
// look-alikes; in root-families-demo plimtor and skarvus share UNIT TWO,
// glorbare and vexanare are in UNIT ONE and have look-alikes.
func TestComposeRelearnRootFamilyRounds_CompanionPreference(t *testing.T) {
	svc := newRootFamilyService(t, mock.NewClient(), &fakeRootFamilyRepo{})
	f := func(nb, origin string) RootFamily { return catalogFamily(t, svc, nb, origin) }
	plimtor, skarvus := f(rootFamilyDemoID, "plimtor"), f(rootFamilyDemoID, "skarvus")
	glorbare := f(rootFamilyDemoID, "glorbare")
	ducere := f("roots-untyped", "ducere")
	facere, agere := f("latin-verbs", "facere"), f("latin-verbs", "agere")
	missed := func(fs ...RootFamily) map[string]bool {
		m := make(map[string]bool)
		for _, x := range fs {
			m[x.Key.Canonical()] = true
		}
		return m
	}

	tests := []struct {
		name     string
		families []RootFamily
		missed   map[string]bool
		want     []string // the one round's families, anchor first
		anyOrder bool     // two misses: either one may anchor
	}{
		{
			name:     "1. the same unit wins over the same notebook and other notebooks",
			families: []RootFamily{ducere, glorbare, plimtor, skarvus, facere},
			missed:   missed(plimtor),
			want:     []string{"root-families-demo/plimtor", "root-families-demo/skarvus"},
		},
		{
			name:     "2. else the same notebook wins over other notebooks",
			families: []RootFamily{ducere, facere, agere, plimtor, glorbare},
			missed:   missed(plimtor),
			want:     []string{"root-families-demo/plimtor", "root-families-demo/glorbare"},
		},
		{
			name:     "3. else ONE family of another played notebook",
			families: []RootFamily{ducere, plimtor},
			missed:   missed(ducere),
			want:     []string{"roots-untyped/ducere", "root-families-demo/plimtor"},
		},
		{
			name:     "3. a missed family of another notebook is preferred there",
			families: []RootFamily{ducere, facere, agere, plimtor},
			missed:   missed(ducere, plimtor),
			want:     []string{"roots-untyped/ducere", "root-families-demo/plimtor"},
			anyOrder: true,
		},
		{
			name:     "a family with look-alikes still borrows from another notebook",
			families: []RootFamily{glorbare, ducere},
			missed:   missed(glorbare),
			want:     []string{"root-families-demo/glorbare", "roots-untyped/ducere"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for seed := int64(0); seed < 20; seed++ {
				got := composeRelearnRootFamilyRounds(tt.families, tt.missed, nil, rand.New(rand.NewSource(seed)))
				require.NotEmpty(t, got.Rounds, "seed %d", seed)
				assert.Empty(t, got.Undrillable, "seed %d", seed)
				if tt.anyOrder {
					assert.ElementsMatch(t, tt.want, roundOrigins(got.Rounds[0]), "seed %d", seed)
				} else {
					assert.Equal(t, tt.want, roundOrigins(got.Rounds[0]), "seed %d", seed)
				}
				assert.Len(t, got.Rounds, 1, "seed %d: every miss is a target of the one round", seed)
			}
		})
	}

	t.Run("with look-alikes, a borrowed companion AND the look-alikes are sorted", func(t *testing.T) {
		for seed := int64(0); seed < 20; seed++ {
			got := composeRelearnRootFamilyRounds([]RootFamily{glorbare, ducere}, missed(glorbare), nil, rand.New(rand.NewSource(seed)))
			require.Len(t, got.Rounds, 1)
			r := got.Rounds[0].Round
			assert.Equal(t, []string{"root-families-demo/glorbare", "roots-untyped/ducere"}, roundOrigins(got.Rounds[0]), "seed %d", seed)
			assert.True(t, r.HasLookAlikes, "seed %d", seed)
			assert.Contains(t, r.Words, "glorbin", "seed %d: glorbare's look-alike joins on top", seed)
		}
	})

	t.Run("no companion anywhere but look-alikes: a look-alike-only round", func(t *testing.T) {
		got := composeRelearnRootFamilyRounds([]RootFamily{glorbare}, missed(glorbare), nil, rand.New(rand.NewSource(1)))
		require.Len(t, got.Rounds, 1)
		assert.Equal(t, []string{"root-families-demo/glorbare"}, roundOrigins(got.Rounds[0]))
		assert.True(t, got.Rounds[0].Round.HasLookAlikes)
		assert.Empty(t, got.Undrillable)
	})

	t.Run("no companion and no look-alike anywhere: undrillable", func(t *testing.T) {
		got := composeRelearnRootFamilyRounds([]RootFamily{ducere}, missed(ducere), nil, rand.New(rand.NewSource(1)))
		assert.Empty(t, got.Rounds)
		assert.Equal(t, []learning.RootFamilyKey{ducere.Key}, got.Undrillable)
	})

	t.Run("a miss already targeted elsewhere still serves as an uncounted companion", func(t *testing.T) {
		// plimtor and skarvus are both missed and share a unit, so one round
		// covers both; ducere then borrows one of them as a non-target.
		for seed := int64(0); seed < 20; seed++ {
			got := composeRelearnRootFamilyRounds([]RootFamily{plimtor, skarvus, ducere}, missed(plimtor, skarvus, ducere), nil, rand.New(rand.NewSource(seed)))
			assert.Empty(t, got.Undrillable, "seed %d", seed)
			assert.Equal(t, []string{"ducere", "plimtor", "skarvus"}, relearnTargets(got.Rounds), "seed %d: each miss a target exactly once", seed)
		}
	})
}

func TestLoadRelearnRootFamilies_BorrowsFromPlayedNotebooks(t *testing.T) {
	now := time.Now()
	window := now.Add(-24 * time.Hour)
	ducere := learning.RootFamilyKey{NotebookID: "roots-untyped", Origin: "ducere", Language: "Latin"}

	t.Run("no other notebook played: undrillable", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{logs: []learning.RootFamilyLog{rfLog(0, ducere, "misunderstood", now.Add(-time.Hour))}}
		svc := newRootFamilyService(t, mock.NewClient(), repo)
		got, err := svc.LoadRelearnRootFamilies(context.Background(), 0, window, rand.New(rand.NewSource(1)))
		require.NoError(t, err)
		assert.Empty(t, got.Rounds, "visible but never played notebooks lend nothing")
		assert.Equal(t, []learning.RootFamilyKey{ducere}, got.Undrillable)
	})

	t.Run("a played notebook lends a companion, named in the round", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{}
		svc := newRootFamilyService(t, mock.NewClient(), repo)
		repo.logs = []learning.RootFamilyLog{
			rfLog(0, ducere, "misunderstood", now.Add(-time.Hour)),
			rfLog(0, demoKey(t, svc, "plimtor"), "understood", now.Add(-time.Hour)),
		}
		require.NoError(t, repo.Skip(context.Background(), 0, demoKey(t, svc, "skarvus"), now))
		for seed := int64(0); seed < 20; seed++ {
			got, err := svc.LoadRelearnRootFamilies(context.Background(), 0, window, rand.New(rand.NewSource(seed)))
			require.NoError(t, err)
			require.Len(t, got.Rounds, 1)
			r := got.Rounds[0]
			assert.Equal(t, []learning.RootFamilyKey{ducere}, r.Targets)
			require.Len(t, r.Round.Families, 2)
			companion := r.Round.Families[1]
			assert.Equal(t, rootFamilyDemoID, companion.NotebookID)
			assert.NotEqual(t, "skarvus", companion.Origin, "an excluded family is never a companion")
			assert.Equal(t, "Root Families (demo)", r.NotebookNames[rootFamilyDemoID])
			assert.Equal(t, "Untyped roots (demo)", r.NotebookNames["roots-untyped"])

			// Submit re-resolves the cross-notebook companion statelessly.
			res, err := svc.SubmitRelearnRootFamilyRound(context.Background(), 0, sortRound(t, svc, r.Round, func(f RootFamily) string { return f.Meaning }), window)
			require.NoError(t, err)
			require.Len(t, res.Families, 2)
			assert.True(t, res.Families[0].Correct)
		}
	})
}

// Families the learner just answered correctly are companions only as the
// last resort: shown again while sorting, they look like Relearn re-asking
// roots the learner got right.
func TestComposeRelearnRootFamilyRounds_RecentlyCorrectLastResort(t *testing.T) {
	svc := newRootFamilyService(t, mock.NewClient(), &fakeRootFamilyRepo{})
	f := func(nb, origin string) RootFamily { return catalogFamily(t, svc, nb, origin) }
	plimtor, skarvus := f(rootFamilyDemoID, "plimtor"), f(rootFamilyDemoID, "skarvus")
	glorbare, vexanare := f(rootFamilyDemoID, "glorbare"), f(rootFamilyDemoID, "vexanare")
	ducere := f("roots-untyped", "ducere")
	set := func(fs ...RootFamily) map[string]bool {
		m := make(map[string]bool)
		for _, x := range fs {
			m[x.Key.Canonical()] = true
		}
		return m
	}

	tests := []struct {
		name     string
		families []RootFamily
		recent   map[string]bool
		want     []string
	}{
		{
			name:     "a just-correct same-unit family yields to the same notebook",
			families: []RootFamily{plimtor, skarvus, glorbare},
			recent:   set(skarvus),
			want:     []string{"root-families-demo/plimtor", "root-families-demo/glorbare"},
		},
		{
			name:     "just-correct families of the notebook yield to another played notebook",
			families: []RootFamily{plimtor, skarvus, glorbare, vexanare, ducere},
			recent:   set(skarvus, glorbare, vexanare),
			want:     []string{"root-families-demo/plimtor", "roots-untyped/ducere"},
		},
		{
			name:     "with nothing else, ONE just-correct family is the last resort, same unit first",
			families: []RootFamily{plimtor, skarvus, glorbare},
			recent:   set(skarvus, glorbare),
			want:     []string{"root-families-demo/plimtor", "root-families-demo/skarvus"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for seed := int64(0); seed < 20; seed++ {
				got := composeRelearnRootFamilyRounds(tt.families, set(plimtor), tt.recent, rand.New(rand.NewSource(seed)))
				require.Len(t, got.Rounds, 1, "seed %d", seed)
				assert.Equal(t, tt.want, roundOrigins(got.Rounds[0]), "seed %d", seed)
			}
		})
	}

	t.Run("the window decides recency: a correct log outside it is not recent", func(t *testing.T) {
		now := time.Now()
		logs := []notebook.LearningRecord{{Status: notebook.LearnedStatusUnderstood, LearnedAt: notebook.NewDate(now.Add(-48 * time.Hour))}}
		assert.Empty(t, relearnRecentStatus(logs, now.Add(-24*time.Hour)))
		assert.Equal(t, notebook.LearnedStatusUnderstood, relearnRecentStatus(logs, now.Add(-72*time.Hour)))
	})
}

// Missed (or due) families are mixed with EACH OTHER across notebooks and
// units, never with a non-missed family of their own unit while another
// missed family can join; rounds are as even as possible.
func TestComposeRelearnRootFamilyRounds_MixesMissedAcrossNotebooks(t *testing.T) {
	svc := newRootFamilyService(t, mock.NewClient(), &fakeRootFamilyRepo{})
	f := func(nb, origin string) RootFamily { return catalogFamily(t, svc, nb, origin) }
	plimtor, skarvus := f(rootFamilyDemoID, "plimtor"), f(rootFamilyDemoID, "skarvus")
	glorbare := f(rootFamilyDemoID, "glorbare")
	ducere := f("roots-untyped", "ducere")
	facere, agere := f("latin-verbs", "facere"), f("latin-verbs", "agere")
	all := []RootFamily{plimtor, skarvus, glorbare, ducere, facere, agere}
	keys := func(fs ...RootFamily) map[string]bool {
		m := make(map[string]bool)
		for _, x := range fs {
			m[x.Key.Canonical()] = true
		}
		return m
	}

	t.Run("three misses from three notebooks share one round, without their unit-mates", func(t *testing.T) {
		missed := keys(plimtor, ducere, facere)
		for seed := int64(0); seed < 20; seed++ {
			got := composeRelearnRootFamilyRounds(all, missed, nil, rand.New(rand.NewSource(seed)))
			require.Len(t, got.Rounds, 1, "seed %d", seed)
			assert.ElementsMatch(t, []string{"root-families-demo/plimtor", "roots-untyped/ducere", "latin-verbs/facere"}, roundOrigins(got.Rounds[0]), "seed %d", seed)
			assert.Len(t, got.Rounds[0].Targets, 3, "seed %d: every miss is a target", seed)
		}
	})

	t.Run("four misses make two rounds of two, every one a target once", func(t *testing.T) {
		missed := keys(plimtor, ducere, facere, glorbare)
		for seed := int64(0); seed < 20; seed++ {
			got := composeRelearnRootFamilyRounds(all, missed, nil, rand.New(rand.NewSource(seed)))
			require.Len(t, got.Rounds, 2, "seed %d", seed)
			var targets []string
			for _, r := range got.Rounds {
				assert.Len(t, r.Round.Families, 2, "seed %d: %v", seed, roundOrigins(r))
				assert.Len(t, r.Targets, 2, "seed %d: only misses, no companion", seed)
				for _, k := range r.Targets {
					targets = append(targets, k.Canonical())
				}
			}
			assert.ElementsMatch(t, []string{plimtor.Key.Canonical(), ducere.Key.Canonical(), facere.Key.Canonical(), glorbare.Key.Canonical()}, targets, "seed %d", seed)
		}
	})
}

func TestEvenRoundSize(t *testing.T) {
	for n, want := range map[int]int{0: 1, 1: 1, 2: 2, 3: 3, 4: 2, 5: 3, 6: 3, 7: 3, 8: 3, 10: 3} {
		assert.Equal(t, want, evenRoundSize(n), "n=%d", n)
	}
}
