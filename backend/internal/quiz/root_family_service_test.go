package quiz

import (
	"context"
	"errors"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/learning"
	mock_inference "github.com/at-ishikawa/langner/internal/mocks/inference"
)

const rootFamilyDemoID = "root-families-demo"

// fakeRootFamilyRepo is an in-memory RootFamilyRepository.
type fakeRootFamilyRepo struct {
	logs      []learning.RootFamilyLog
	skips     map[string]learning.RootFamilySkip
	createErr error
}

func (r *fakeRootFamilyRepo) FindLogs(_ context.Context, userID int64, _ []string) ([]learning.RootFamilyLog, error) {
	var out []learning.RootFamilyLog
	for i := len(r.logs) - 1; i >= 0; i-- { // newest first
		if r.logs[i].UserID == userID {
			out = append(out, r.logs[i])
		}
	}
	return out, nil
}

func (r *fakeRootFamilyRepo) FindSkips(context.Context, int64, []string) ([]learning.RootFamilySkip, error) {
	var out []learning.RootFamilySkip
	for _, s := range r.skips {
		out = append(out, s)
	}
	return out, nil
}

func (r *fakeRootFamilyRepo) CreateLogs(_ context.Context, logs []learning.RootFamilyLog) ([]int64, error) {
	if r.createErr != nil {
		return nil, r.createErr
	}
	ids := make([]int64, len(logs))
	for i, l := range logs {
		l.ID = int64(len(r.logs) + 1)
		ids[i] = l.ID
		r.logs = append(r.logs, l)
	}
	return ids, nil
}

func (r *fakeRootFamilyRepo) FindLog(_ context.Context, userID, id int64) (learning.RootFamilyLog, bool, error) {
	for _, l := range r.logs {
		if l.ID == id && l.UserID == userID {
			return l, true, nil
		}
	}
	return learning.RootFamilyLog{}, false, nil
}

func (r *fakeRootFamilyRepo) UpdateLog(_ context.Context, userID, id int64, v learning.RootFamilyLogValues) error {
	for i, l := range r.logs {
		if l.ID == id && l.UserID == userID {
			r.logs[i].MeaningCorrect, r.logs[i].Status, r.logs[i].Quality, r.logs[i].IntervalDays = v.MeaningCorrect, v.Status, v.Quality, v.IntervalDays
			return nil
		}
	}
	return errors.New("no such log")
}

func (r *fakeRootFamilyRepo) Skip(_ context.Context, _ int64, key learning.RootFamilyKey, at time.Time) error {
	if r.skips == nil {
		r.skips = make(map[string]learning.RootFamilySkip)
	}
	r.skips[key.Canonical()] = learning.RootFamilySkip{Key: key, SkippedAt: at}
	return nil
}

func (r *fakeRootFamilyRepo) Resume(_ context.Context, _ int64, key learning.RootFamilyKey) (bool, error) {
	if _, ok := r.skips[key.Canonical()]; !ok {
		return false, nil
	}
	delete(r.skips, key.Canonical())
	return true, nil
}

// newRootFamilyService builds the Service over the example notebooks (the
// directories config.example.yml wires) with grader as the meaning grader.
func newRootFamilyService(t *testing.T, grader inference.Client, repo learning.RootFamilyRepository) *Service {
	t.Helper()
	return newRootFamilyServiceIn(t, t.TempDir(), grader, repo)
}

// newRootFamilyServiceIn is newRootFamilyService with the word-level learning
// history kept in learningDir.
func newRootFamilyServiceIn(t *testing.T, learningDir string, grader inference.Client, repo learning.RootFamilyRepository) *Service {
	t.Helper()
	svc := NewService(exampleNotebooksConfig(t, learningDir), inference.StaticResolver(grader), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{Algorithm: "modified_sm2"})
	svc.SetRootFamilyRepository(repo)
	return svc
}

// sortRound answers a round: each word in its family's group (in the round's
// family order), look-alikes in Not related, and meaning per group.
func sortRound(t *testing.T, svc *Service, round RootFamilyRound, meaning func(RootFamily) string) RootFamilySubmission {
	t.Helper()
	catalog, err := svc.loadRootFamilyCatalog(0)
	require.NoError(t, err)
	sub := RootFamilySubmission{Families: round.Families, Targets: round.Targets, Groups: make([]RootFamilyGroup, len(round.Families))}
	for i, k := range round.Families {
		f, ok := catalog.find(k)
		require.True(t, ok)
		sub.Groups[i].Meaning = meaning(f)
	}
	for _, w := range round.Words {
		home := -1
		for i, k := range round.Families {
			f, _ := catalog.find(k)
			for _, m := range f.Members {
				if m.Word == w {
					home = i
				}
			}
		}
		if home < 0 {
			sub.NotRelated = append(sub.NotRelated, w)
			continue
		}
		sub.Groups[home].Words = append(sub.Groups[home].Words, w)
	}
	return sub
}

func demoSummary(t *testing.T, opts RootFamilyOptions) RootFamilyNotebookSummary {
	t.Helper()
	for _, n := range opts.Notebooks {
		if n.NotebookID == rootFamilyDemoID {
			return n
		}
	}
	require.Fail(t, "demo notebook missing from the options")
	return RootFamilyNotebookSummary{}
}

func startDemo(t *testing.T, svc *Service, seed int64) []RootFamilyRound {
	t.Helper()
	rounds, err := svc.StartRootFamilyQuiz(context.Background(), 0, []string{rootFamilyDemoID}, nil, rand.New(rand.NewSource(seed)))
	require.NoError(t, err)
	require.NotEmpty(t, rounds)
	return rounds
}

func TestStartRootFamilyQuiz_ExampleNotebook(t *testing.T) {
	svc := newRootFamilyService(t, mock.NewClient(), &fakeRootFamilyRepo{})
	rounds := startDemo(t, svc, 1)

	quizzed := make(map[string]bool)
	for _, r := range rounds {
		for _, k := range r.Families {
			assert.Equal(t, rootFamilyDemoID, k.NotebookID)
			quizzed[k.Origin] = true
		}
	}
	assert.Equal(t, map[string]bool{"glorbare": true, "vexanare": true, "plimtor": true, "skarvus": true}, quizzed,
		"every root with 2+ words is quizzed once; prefixes, suffixes and the one-word zundrare are not")

	_, err := svc.StartRootFamilyQuiz(context.Background(), 0, []string{"no-such-notebook"}, nil, rand.New(rand.NewSource(1)))
	assert.Equal(t, apperr.RootFamilyNotebookNotFound, apperr.CodeOf(err))

	noDB := newRootFamilyService(t, mock.NewClient(), nil)
	_, err = noDB.StartRootFamilyQuiz(context.Background(), 0, []string{rootFamilyDemoID}, nil, rand.New(rand.NewSource(1)))
	assert.Equal(t, apperr.RootFamilyNoDatabase, apperr.CodeOf(err))
}

// The feedback gives each member word its definition's note as written (the
// example notebook's "Link: …" sentences), empty for a word without one. A word
// declared in two notebooks (examples/definitions/roots-demo's confection has
// no note; examples/etymology/latin-verbs declares it again with one) keeps one
// merged note.
func TestRootFamily_MemberNote_ExampleNotebooks(t *testing.T) {
	svc := newRootFamilyService(t, mock.NewClient(), &fakeRootFamilyRepo{})
	notes := make(map[string]string)
	for _, round := range startDemo(t, svc, 1) {
		res, err := svc.SubmitRootFamilyRound(context.Background(), 0, sortRound(t, svc, round, func(f RootFamily) string { return f.Meaning }))
		require.NoError(t, err)
		for _, f := range res.Families {
			for _, m := range f.Members {
				notes[m.Word] = m.Note
			}
		}
	}
	assert.Equal(t, `Link: shining → making something shine. From L. glorbare, "to shine."`, notes["glorbify"])
	assert.Equal(t, `Link: carrying → moving things between places. From L. vexanare, "to carry."`, notes["vexanate"])
	require.Contains(t, notes, "glorpish")
	assert.Empty(t, notes["glorpish"], "a word without a note has none")

	catalog, err := svc.loadRootFamilyCatalog(0)
	require.NoError(t, err)
	facere, ok := catalog.find(learning.RootFamilyKey{NotebookID: "latin-verbs", Origin: "facere", Language: "Latin"})
	require.True(t, ok)
	var confection []RootFamilyMember
	for _, m := range facere.Members {
		if m.Word == "confection" {
			confection = append(confection, m)
		}
	}
	require.Len(t, confection, 1, "a word declared twice is one member")
	assert.Equal(t, `con- ("together") + fect (from facere, "to make") = something put together`, confection[0].Note)
}

// TestRootFamilySections pins the per-unit counts the vocabulary start screen
// shows under a notebook's sections, and that narrowing a start to a unit asks
// exactly that unit's families — the count is what the session asks.
func TestRootFamilySections(t *testing.T) {
	svc := newRootFamilyService(t, mock.NewClient(), &fakeRootFamilyRepo{})
	opts, err := svc.RootFamilyOptions(context.Background(), 0)
	require.NoError(t, err)
	demo := demoSummary(t, opts)
	assert.Equal(t, []RootFamilySectionSummary{
		// glorbare is declared in both units; it belongs to the first.
		{Title: "UNIT ONE", FamilyCount: 2, DueFamilyCount: 2},
		{Title: "UNIT TWO", FamilyCount: 2, DueFamilyCount: 2},
	}, demo.Sections)
	sectionTotal := 0
	for _, sec := range demo.Sections {
		sectionTotal += sec.DueFamilyCount
	}
	assert.Equal(t, demo.DueFamilyCount, sectionTotal)

	for _, tc := range []struct {
		sections map[string][]string
		want     map[string]bool
	}{
		{map[string][]string{rootFamilyDemoID: {"UNIT ONE"}}, map[string]bool{"glorbare": true, "vexanare": true}},
		{map[string][]string{rootFamilyDemoID: {"UNIT TWO"}}, map[string]bool{"plimtor": true, "skarvus": true}},
		{map[string][]string{rootFamilyDemoID: {}}, map[string]bool{"glorbare": true, "vexanare": true, "plimtor": true, "skarvus": true}},
	} {
		rounds, err := svc.StartRootFamilyQuiz(context.Background(), 0, []string{rootFamilyDemoID}, tc.sections, rand.New(rand.NewSource(1)))
		require.NoError(t, err)
		quizzed := make(map[string]bool)
		for _, r := range rounds {
			for _, k := range r.Families {
				quizzed[k.Origin] = true
			}
		}
		assert.Equal(t, tc.want, quizzed, "sections %v", tc.sections)
	}
}

func TestSubmitRootFamilyRound(t *testing.T) {
	ctx := context.Background()
	correctMeaning := func(f RootFamily) string { return f.Meaning }

	t.Run("perfect answer is correct and schedules every family", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{}
		svc := newRootFamilyService(t, mock.NewClient(), repo)
		round := startDemo(t, svc, 1)[0]
		res, err := svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, correctMeaning))
		require.NoError(t, err)
		require.Len(t, res.Families, len(round.Families))
		require.Len(t, repo.logs, len(round.Families), "one log per family")
		for i, r := range res.Families {
			assert.True(t, r.SortedCorrectly)
			assert.True(t, r.MeaningCorrect)
			assert.True(t, r.Correct)
			assert.NotEmpty(t, r.NextReviewDate)
			assert.Equal(t, round.Families[i], repo.logs[i].Key)
			assert.Equal(t, "understood", repo.logs[i].Status)
			assert.Positive(t, repo.logs[i].IntervalDays)
			assert.GreaterOrEqual(t, len(r.Members), 2)
		}
	})

	t.Run("a correct round grows the family's interval; a wrong one makes it due again", func(t *testing.T) {
		// Each family of the round was answered right 3 days ago with a
		// 3-day interval, so it is due again now.
		seededRound := func() (*Service, *fakeRootFamilyRepo, RootFamilyRound) {
			repo := &fakeRootFamilyRepo{}
			svc := newRootFamilyService(t, mock.NewClient(), repo)
			round := startDemo(t, svc, 1)[0]
			earlier := time.Now().AddDate(0, 0, -3).Add(-time.Minute)
			for _, k := range round.Families {
				repo.logs = append(repo.logs, learning.RootFamilyLog{Key: k, Status: "understood", Quality: 4, IntervalDays: 3, LearnedAt: earlier})
			}
			return svc, repo, round
		}

		svc, repo, round := seededRound()
		seeded := len(repo.logs)
		_, err := svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, correctMeaning))
		require.NoError(t, err)
		require.Len(t, repo.logs[seeded:], len(round.Targets))
		for _, l := range repo.logs[seeded:] {
			assert.Equal(t, "understood", l.Status)
			assert.Greater(t, l.IntervalDays, 3, "family %s", l.Key.Canonical())
		}
		// Answered right, the round is not due any more: submitting it again
		// saves nothing.
		_, err = svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, correctMeaning))
		assert.Equal(t, apperr.RootFamilyTargetMismatch, apperr.CodeOf(err))

		svc, repo, round = seededRound()
		seeded = len(repo.logs)
		_, err = svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, func(RootFamily) string { return "" }))
		require.NoError(t, err)
		for _, l := range repo.logs[seeded:] {
			assert.Equal(t, "misunderstood", l.Status)
		}
		opts, err := svc.RootFamilyOptions(ctx, 0)
		require.NoError(t, err)
		assert.Equal(t, 4, demoSummary(t, opts).DueFamilyCount, "the missed families are due again, the others were never studied")
	})

	t.Run("a companion that isn't due is graded for the feedback but not saved", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{}
		svc := newRootFamilyService(t, mock.NewClient(), repo)
		recent := time.Now().Add(-time.Hour)
		for _, o := range []string{"glorbare", "vexanare", "skarvus"} {
			repo.logs = append(repo.logs, learning.RootFamilyLog{Key: demoKey(t, svc, o), Status: "understood", Quality: 4, IntervalDays: 7, LearnedAt: recent})
		}
		seeded := len(repo.logs)
		opts, err := svc.RootFamilyOptions(ctx, 0)
		require.NoError(t, err)
		require.Equal(t, 1, demoSummary(t, opts).DueFamilyCount, "only plimtor is due")

		rounds := startDemo(t, svc, 1)
		require.Len(t, rounds, 1)
		require.Len(t, rounds[0].Families, 2, "plimtor needs a companion to sort against")
		require.Equal(t, []learning.RootFamilyKey{demoKey(t, svc, "plimtor")}, rounds[0].Targets)
		res, err := svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, rounds[0], correctMeaning))
		require.NoError(t, err)
		for _, r := range res.Families {
			counted := r.Family.Origin == "plimtor"
			assert.Equal(t, counted, r.Counted, r.Family.Origin)
			assert.Equal(t, counted, r.AttemptID != 0, r.Family.Origin)
			assert.Equal(t, counted, r.NextReviewDate != "", r.Family.Origin)
		}
		require.Len(t, repo.logs[seeded:], 1, "one row: the due family's")
		assert.Equal(t, "plimtor", repo.logs[seeded].Key.Origin)
	})

	t.Run("feedback lists every member, also those not in the round", func(t *testing.T) {
		svc := newRootFamilyService(t, mock.NewClient(), &fakeRootFamilyRepo{})
		for _, round := range startDemo(t, svc, 2) {
			res, err := svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, correctMeaning))
			require.NoError(t, err)
			for _, r := range res.Families {
				if r.Family.Origin != "glorbare" {
					continue
				}
				var words []string
				for _, m := range r.Members {
					words = append(words, m.Word)
					assert.NotEmpty(t, m.Meaning)
				}
				assert.Equal(t, []string{"glorbescent", "glorbify", "glorbivexant", "glorpish", "reglorbant"}, words)
			}
		}
	})

	t.Run("a wrong sort keeps the family due", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{}
		svc := newRootFamilyService(t, mock.NewClient(), repo)
		var round RootFamilyRound
		for _, r := range startDemo(t, svc, 1) {
			if len(r.Families) >= 2 {
				round = r
				break
			}
		}
		require.NotEmpty(t, round.Families)
		sub := sortRound(t, svc, round, correctMeaning)
		moved := sub.Groups[0].Words[0]
		sub.Groups[0].Words = sub.Groups[0].Words[1:]
		sub.Groups[1].Words = append(sub.Groups[1].Words, moved)

		res, err := svc.SubmitRootFamilyRound(ctx, 0, sub)
		require.NoError(t, err)
		assert.False(t, res.Families[0].Correct)
		assert.False(t, res.Families[1].SortedCorrectly, "the family whose group got the stray word is wrong too")
		var misplaced RootFamilyMemberResult
		for _, m := range res.Families[0].Members {
			if m.Word == moved {
				misplaced = m
			}
		}
		assert.True(t, misplaced.InRound)
		assert.False(t, misplaced.PlacedCorrectly)
		assert.Equal(t, 1, misplaced.PlacedGroup)
		assert.Equal(t, "misunderstood", repo.logs[0].Status)

		opts, err := svc.RootFamilyOptions(ctx, 0)
		require.NoError(t, err)
		demo := demoSummary(t, opts)
		assert.Equal(t, 4, demo.FamilyCount)
		correct := 0
		for _, r := range res.Families {
			if r.Correct {
				correct++
			}
		}
		assert.Equal(t, 4-correct, demo.DueFamilyCount, "only the correctly answered families stop being due")
	})

	t.Run("an empty meaning is wrong without asking the grader", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{}
		grader := mock_inference.NewMockClient(gomock.NewController(t)) // any call fails the test
		svc := newRootFamilyService(t, grader, repo)
		round := startDemo(t, svc, 1)[0]
		res, err := svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, func(RootFamily) string { return "  " }))
		require.NoError(t, err)
		for _, r := range res.Families {
			assert.True(t, r.SortedCorrectly)
			assert.False(t, r.MeaningCorrect)
			assert.False(t, r.Correct)
		}
	})

	t.Run("a failed save is an error and returns no result", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{createErr: errors.New("connection reset")}
		svc := newRootFamilyService(t, mock.NewClient(), repo)
		round := startDemo(t, svc, 1)[0]
		res, err := svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, correctMeaning))
		require.Error(t, err)
		assert.Equal(t, apperr.RootFamilySaveFailed, apperr.CodeOf(err))
		assert.Empty(t, res.Families)
	})

	t.Run("malformed or stale rounds are coded errors and save nothing", func(t *testing.T) {
		repo := &fakeRootFamilyRepo{}
		svc := newRootFamilyService(t, mock.NewClient(), repo)
		round := startDemo(t, svc, 1)[0]

		stale := sortRound(t, svc, round, correctMeaning)
		renamed := func(keys []learning.RootFamilyKey) []learning.RootFamilyKey {
			out := append([]learning.RootFamilyKey{}, keys...)
			for i := range out {
				if out[i] == round.Families[0] {
					out[i].Origin = "glorbaroo"
				}
			}
			return out
		}
		stale.Families, stale.Targets = renamed(stale.Families), renamed(stale.Targets)
		_, err := svc.SubmitRootFamilyRound(ctx, 0, stale)
		assert.Equal(t, apperr.RootFamilyNotFound, apperr.CodeOf(err))

		// The targets must be distinct due families of the round.
		for name, targets := range map[string][]learning.RootFamilyKey{
			"none":         nil,
			"not in round": {demoKey(t, svc, "zundrare")},
			"twice":        {round.Targets[0], round.Targets[0]},
		} {
			bad := sortRound(t, svc, round, correctMeaning)
			bad.Targets = targets
			_, err = svc.SubmitRootFamilyRound(ctx, 0, bad)
			assert.Equal(t, apperr.RootFamilyTargetMismatch, apperr.CodeOf(err), name)
		}

		foreign := sortRound(t, svc, round, correctMeaning)
		foreign.NotRelated = append(foreign.NotRelated, "zundrate")
		_, err = svc.SubmitRootFamilyRound(ctx, 0, foreign)
		assert.Equal(t, apperr.RootFamilyWordNotInRound, apperr.CodeOf(err))

		twice := sortRound(t, svc, round, correctMeaning)
		twice.NotRelated = append(twice.NotRelated, twice.Groups[0].Words[0])
		_, err = svc.SubmitRootFamilyRound(ctx, 0, twice)
		assert.Equal(t, apperr.RootFamilyInvalidSubmission, apperr.CodeOf(err))

		missing := sortRound(t, svc, round, correctMeaning)
		missing.Groups[0].Words = nil
		_, err = svc.SubmitRootFamilyRound(ctx, 0, missing)
		assert.Equal(t, apperr.RootFamilyInvalidSubmission, apperr.CodeOf(err))

		assert.Empty(t, repo.logs)
	})
}

func TestExcludeResumeRootFamily(t *testing.T) {
	ctx := context.Background()
	repo := &fakeRootFamilyRepo{}
	svc := newRootFamilyService(t, mock.NewClient(), repo)
	key := learning.RootFamilyKey{NotebookID: rootFamilyDemoID, Origin: "plimtor", Language: "Greek"}

	require.NoError(t, svc.ExcludeRootFamily(ctx, 0, key))
	for _, r := range startDemo(t, svc, 1) {
		for _, k := range r.Families {
			assert.NotEqual(t, key.Canonical(), k.Canonical(), "an excluded family is not quizzed")
		}
	}
	page, err := svc.ExcludedRootFamilies(ctx, 0, rootFamilyDemoID, 0, 0)
	require.NoError(t, err)
	require.Len(t, page.Families, 1)
	assert.Equal(t, key, page.Families[0].Key)
	assert.Equal(t, 1, page.Total)

	require.NoError(t, svc.ResumeRootFamily(ctx, 0, key))
	assert.Equal(t, apperr.RootFamilyNotExcluded, apperr.CodeOf(svc.ResumeRootFamily(ctx, 0, key)), "resuming twice changes nothing, so it fails")

	unknown := learning.RootFamilyKey{NotebookID: rootFamilyDemoID, Origin: "re", Language: "Latin"}
	assert.Equal(t, apperr.RootFamilyNotFound, apperr.CodeOf(svc.ExcludeRootFamily(ctx, 0, unknown)), "a prefix is not a family")
}

func TestExcludedRootFamilies(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	key := func(origin, language string) learning.RootFamilyKey {
		return learning.RootFamilyKey{NotebookID: rootFamilyDemoID, Origin: origin, Language: language}
	}
	skip := func(k learning.RootFamilyKey, minutes int) learning.RootFamilySkip {
		return learning.RootFamilySkip{Key: k, SkippedAt: base.Add(time.Duration(minutes) * time.Minute)}
	}
	repo := &fakeRootFamilyRepo{skips: make(map[string]learning.RootFamilySkip)}
	for _, sk := range []learning.RootFamilySkip{
		skip(key("glorbare", "Latin"), 1),
		skip(key("vexanare", "Latin"), 4),
		skip(key("plimtor", "Greek"), 3),
		skip(key("skarvus", "Latin"), 3),
		// No longer a family of the notebook: never listed or counted.
		skip(key("glorbaroo", "Latin"), 9),
	} {
		repo.skips[sk.Key.Canonical()] = sk
	}
	svc := newRootFamilyService(t, mock.NewClient(), repo)
	origins := func(fs []RootFamily) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Origin)
		}
		return out
	}

	tests := []struct {
		name     string
		pageSize int
		offset   int
		want     []string
	}{
		{name: "default page size lists all, newest first, ties by key", want: []string{"vexanare", "plimtor", "skarvus", "glorbare"}},
		{name: "first page", pageSize: 2, want: []string{"vexanare", "plimtor"}},
		{name: "last page", pageSize: 2, offset: 2, want: []string{"skarvus", "glorbare"}},
		{name: "a short last page", pageSize: 3, offset: 3, want: []string{"glorbare"}},
		{name: "past the end", pageSize: 2, offset: 10},
		{name: "the largest page size", pageSize: ExcludedRootFamiliesMaxPageSize, want: []string{"vexanare", "plimtor", "skarvus", "glorbare"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.ExcludedRootFamilies(ctx, 0, rootFamilyDemoID, tt.pageSize, tt.offset)
			require.NoError(t, err)
			assert.Equal(t, tt.want, origins(got.Families))
			assert.Equal(t, 4, got.Total)
			assert.NotEmpty(t, got.NotebookName)
		})
	}

	errTests := []struct {
		name       string
		notebookID string
		pageSize   int
		offset     int
		want       apperr.Code
	}{
		{name: "page size over the cap", notebookID: rootFamilyDemoID, pageSize: ExcludedRootFamiliesMaxPageSize + 1, want: apperr.RootFamilyInvalidPage},
		{name: "negative page size", notebookID: rootFamilyDemoID, pageSize: -1, want: apperr.RootFamilyInvalidPage},
		{name: "negative offset", notebookID: rootFamilyDemoID, offset: -1, want: apperr.RootFamilyInvalidPage},
		{name: "not an etymology notebook", notebookID: "no-such-notebook", want: apperr.RootFamilyNotebookNotFound},
	}
	for _, tt := range errTests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := svc.ExcludedRootFamilies(ctx, 0, tt.notebookID, tt.pageSize, tt.offset)
			assert.Equal(t, tt.want, apperr.CodeOf(err))
		})
	}
}

// wordHistorySnapshot is every file of the word-level learning history
// directory with its content.
func wordHistorySnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		out[path] = string(b)
		return err
	}))
	return out
}

// TestRootFamily_NeverTouchesWordHistory: starting, submitting (right and
// wrong), excluding and resuming root families never creates or changes a
// word's learning history, which already holds a Standard answer.
func TestRootFamily_NeverTouchesWordHistory(t *testing.T) {
	ctx := context.Background()
	learningDir := t.TempDir()
	svc := newRootFamilyServiceIn(t, learningDir, mock.NewClient(), &fakeRootFamilyRepo{})
	cards, err := svc.LoadCards(0, []string{rootFamilyDemoID}, true, nil)
	require.NoError(t, err)
	require.NotEmpty(t, cards)
	require.NoError(t, svc.SaveResult(ctx, 0, cards[0], GradeResult{Correct: true, Quality: 4}, 1000))
	before := wordHistorySnapshot(t, learningDir)
	require.NotEmpty(t, before, "the Standard answer is in the word history")

	for i, round := range startDemo(t, svc, 1) {
		sub := sortRound(t, svc, round, func(f RootFamily) string { return f.Meaning })
		if i == 0 {
			sub.Groups[0].Meaning = ""
		}
		_, err := svc.SubmitRootFamilyRound(ctx, 0, sub)
		require.NoError(t, err)
	}
	key := learning.RootFamilyKey{NotebookID: rootFamilyDemoID, Origin: "plimtor", Language: "Greek"}
	require.NoError(t, svc.ExcludeRootFamily(ctx, 0, key))
	require.NoError(t, svc.ResumeRootFamily(ctx, 0, key))

	assert.Equal(t, before, wordHistorySnapshot(t, learningDir))
}

// fastGrader is the mock grader, except that every correct meaning comes back
// with the "fast" quality 5 — what a real grader gives most correct roots.
type fastGrader struct{ *mock.Client }

func (g fastGrader) AnswerMeanings(ctx context.Context, req inference.AnswerMeaningsRequest) (inference.AnswerMeaningsResponse, error) {
	res, err := g.Client.AnswerMeanings(ctx, req)
	for i := range res.Answers {
		for j := range res.Answers[i].AnswersForContext {
			if res.Answers[i].AnswersForContext[j].Correct {
				res.Answers[i].AnswersForContext[j].Quality = 5
			}
		}
	}
	return res, err
}

// A correct root moves one step up the fixed ladder (1 → 7 → 30 days), even
// when the grader rates the meaning "fast": the Roots quiz has no response
// time, so a fast quality must not jump a root just learned to a month away.
func TestSubmitRootFamilyRound_CorrectMovesOneStep(t *testing.T) {
	ctx := context.Background()
	repo := &fakeRootFamilyRepo{}
	learningDir := t.TempDir()
	svc := NewService(exampleNotebooksConfig(t, learningDir), inference.StaticResolver(fastGrader{mock.NewClient()}), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{Algorithm: "fixed", FixedIntervals: []int{1, 7, 30, 90, 365}})
	svc.SetRootFamilyRepository(repo)

	round := startDemo(t, svc, 1)[0]
	_, err := svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, func(f RootFamily) string { return f.Meaning }))
	require.NoError(t, err)
	require.Len(t, repo.logs, len(round.Families))
	for _, l := range repo.logs {
		assert.Equal(t, 7, l.IntervalDays, "a root's first correct answer comes back in 7 days, family %s", l.Key.Canonical())
		assert.Equal(t, 4, l.Quality, "family %s", l.Key.Canonical())
	}

	// Answered right again once the 7 days have passed: the next step, 30.
	for i := range repo.logs {
		repo.logs[i].LearnedAt = repo.logs[i].LearnedAt.AddDate(0, 0, -8)
	}
	first := len(repo.logs)
	_, err = svc.SubmitRootFamilyRound(ctx, 0, sortRound(t, svc, round, func(f RootFamily) string { return f.Meaning }))
	require.NoError(t, err)
	for _, l := range repo.logs[first:] {
		assert.Equal(t, 30, l.IntervalDays, "family %s", l.Key.Canonical())
	}
}
