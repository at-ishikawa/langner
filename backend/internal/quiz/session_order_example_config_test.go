package quiz

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gopkg.in/yaml.v3"

	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
	mock_inference "github.com/at-ishikawa/langner/internal/mocks/inference"
)

// dailyReview is the example notebook of 80 idioms in four weekly decks.
const dailyReview = "daily-review"

// sessionOrderRuns is how many times each session is loaded with shuffling on;
// a shuffle that ignored the priority order would put a non-missed card first
// in nearly every run.
const sessionOrderRuns = 30

// newDailyReviewService builds the example-config service with shuffling ON
// (the server's setting) and the given interval algorithm.
func newDailyReviewService(t *testing.T, learningDir, algorithm string) *Service {
	t.Helper()
	return NewService(
		exampleNotebooksConfig(t, learningDir),
		inference.StaticResolver(mock_inference.NewMockClient(gomock.NewController(t))),
		make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil),
		config.QuizConfig{Algorithm: algorithm, FixedIntervals: []int{1, 7, 30, 90, 365, 1095, 1825}},
	)
}

// sessionOrderSeeder answers every card of the daily-review notebook once in
// one quiz type through the real save path — correctly, and for the words in
// missed a correct answer followed by a wrong one — and returns how to load
// that quiz type's session as entries in order.
type sessionOrderSeeder func(t *testing.T, svc *Service, missed map[string]bool) (quizType notebook.QuizType, load func(sections map[string][]string) []string)

func seedStandard(t *testing.T, svc *Service, missed map[string]bool) (notebook.QuizType, func(map[string][]string) []string) {
	ctx := context.Background()
	cards, err := svc.LoadCards(0, []string{dailyReview}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 80)
	for _, c := range cards {
		require.NoError(t, svc.SaveResult(ctx, 0, c, GradeResult{Correct: true, Quality: 4}, 1000))
		if missed[c.Entry] {
			require.NoError(t, svc.SaveResult(ctx, 0, c, GradeResult{Correct: false, Quality: 1}, 1000))
		}
	}
	return notebook.QuizTypeNotebook, func(sections map[string][]string) []string {
		cards, err := svc.LoadCards(0, []string{dailyReview}, false, sections)
		require.NoError(t, err)
		entries := make([]string, len(cards))
		for i, c := range cards {
			entries[i] = c.Entry
		}
		return entries
	}
}

func seedReverse(t *testing.T, svc *Service, missed map[string]bool) (notebook.QuizType, func(map[string][]string) []string) {
	ctx := context.Background()
	cards, err := svc.LoadReverseCards(0, []string{dailyReview}, false, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 80)
	for _, c := range cards {
		require.NoError(t, svc.SaveReverseResult(ctx, 0, c, GradeResult{Correct: true, Quality: 4}, 1000))
		if missed[c.Expression] {
			require.NoError(t, svc.SaveReverseResult(ctx, 0, c, GradeResult{Correct: false, Quality: 1}, 1000))
		}
	}
	return notebook.QuizTypeReverse, func(sections map[string][]string) []string {
		cards, err := svc.LoadReverseCards(0, []string{dailyReview}, false, false, sections)
		require.NoError(t, err)
		entries := make([]string, len(cards))
		for i, c := range cards {
			entries[i] = c.Expression
		}
		return entries
	}
}

func seedSentence(t *testing.T, svc *Service, missed map[string]bool) (notebook.QuizType, func(map[string][]string) []string) {
	ctx := context.Background()
	// A word is offered in Word → Sentence once it was answered correctly in
	// Word → Meaning.
	standard, err := svc.LoadCards(0, []string{dailyReview}, true, nil)
	require.NoError(t, err)
	for _, c := range standard {
		require.NoError(t, svc.SaveResult(ctx, 0, c, GradeResult{Correct: true, Quality: 4}, 1000))
	}
	cards, err := svc.LoadSentenceCards(0, []string{dailyReview}, false, nil, false, false)
	require.NoError(t, err)
	require.Len(t, cards, 80)
	for _, c := range cards {
		_, err := svc.SaveSentenceResultInfo(ctx, 0, c, GradeResult{Correct: true, Quality: 4}, 1000)
		require.NoError(t, err)
		if missed[c.Entry] {
			_, err := svc.SaveSentenceResultInfo(ctx, 0, c, GradeResult{Correct: false, Quality: 1}, 1000)
			require.NoError(t, err)
		}
	}
	return notebook.QuizTypeSentence, func(sections map[string][]string) []string {
		cards, err := svc.LoadSentenceCards(0, []string{dailyReview}, false, sections, false, false)
		require.NoError(t, err)
		entries := make([]string, len(cards))
		for i, c := range cards {
			entries[i] = c.Entry
		}
		return entries
	}
}

// ageSeries moves the quizType series of every daily-review word back in time,
// as if the answers had been given earlier: a word whose newest answer was
// wrong was missed yesterday, and every other word's newest (correct) answer
// is its interval plus 0–9 days old, so it is due today. Only the dates
// change; the keys and intervals stay as the real save path wrote them.
func ageSeries(t *testing.T, learningDir string, quizType notebook.QuizType, now time.Time) {
	t.Helper()
	path := filepath.Join(learningDir, dailyReview+".yml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var histories []notebook.LearningHistory
	require.NoError(t, yaml.Unmarshal(raw, &histories))
	aged := 0
	for hi := range histories {
		for ei := range histories[hi].Expressions {
			expr := &histories[hi].Expressions[ei]
			logs := expr.GetLogsForQuizType(quizType)
			if len(logs) == 0 {
				continue
			}
			newest := now.Add(-25 * time.Hour)
			if logs[0].Status != notebook.LearnedStatusMisunderstood {
				newest = now.Add(-time.Duration(logs[0].IntervalDays+ei%10)*24*time.Hour - time.Hour)
			}
			for i := range logs {
				logs[i].LearnedAt = notebook.NewDate(newest.Add(-time.Duration(i) * 30 * 24 * time.Hour))
			}
			expr.SetLogsForQuizType(quizType, logs)
			aged++
		}
	}
	require.Equal(t, 80, aged)
	out, err := yaml.Marshal(histories)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, out, 0o644))
}

// TestExampleData_MissedCardsComeFirst drives the daily-review example notebook
// (80 idioms) through the real example config with shuffling on: every word
// is due today, five of them were missed yesterday. Word → Meaning, Meaning →
// Word and Word → Sentence each put those five first in every session, under
// both interval algorithms, so a learner who answers only the first cards of
// a session still reviews their misses the next day.
func TestExampleData_MissedCardsComeFirst(t *testing.T) {
	missed := map[string]bool{
		"spill the beans": true, "time flies": true, "out of the blue": true,
		"on cloud nine": true, "know the ropes": true,
	}
	seeders := map[string]sessionOrderSeeder{
		"Word → Meaning": seedStandard,
		"Meaning → Word": seedReverse,
		"Word → Sentence": seedSentence,
	}
	for _, algorithm := range []string{"modified_sm2", "fixed"} {
		for name, seed := range seeders {
			t.Run(algorithm+"/"+name, func(t *testing.T) {
				learningDir := t.TempDir()
				svc := newDailyReviewService(t, learningDir, algorithm)
				quizType, load := seed(t, svc, missed)
				ageSeries(t, learningDir, quizType, time.Now())

				firsts := make(map[string]bool)
				for run := 0; run < sessionOrderRuns; run++ {
					entries := load(nil)
					require.Len(t, entries, 80, "every word is due")
					got := make(map[string]bool)
					for _, e := range entries[:len(missed)] {
						got[e] = true
					}
					require.Equal(t, missed, got, "run %d: the missed cards come first, got %v", run, entries[:len(missed)])
					firsts[entries[0]] = true
				}
				assert.Greater(t, len(firsts), 1, "the missed cards are shuffled among themselves")
			})
		}
	}
}

// TestExampleData_SectionFilterOrdersWithinSelection selects two of the
// daily-review decks: only their cards are served, and the misses of those
// decks come first — a miss in an unselected deck stays out.
func TestExampleData_SectionFilterOrdersWithinSelection(t *testing.T) {
	missed := map[string]bool{
		"hit the sack": true, "piece of cake": true, // Week 1, not selected
		"in the same boat": true, "the last straw": true, "up in the air": true, // Week 3
	}
	learningDir := t.TempDir()
	svc := newDailyReviewService(t, learningDir, "fixed")
	quizType, load := seedStandard(t, svc, missed)
	ageSeries(t, learningDir, quizType, time.Now())

	sections := map[string][]string{dailyReview: {"Week 2", "Week 3"}}
	want := map[string]bool{"in the same boat": true, "the last straw": true, "up in the air": true}
	for run := 0; run < sessionOrderRuns; run++ {
		entries := load(sections)
		require.Len(t, entries, 40, "two decks of twenty")
		assert.NotContains(t, entries, "hit the sack")
		assert.NotContains(t, entries, "piece of cake")
		got := make(map[string]bool)
		for _, e := range entries[:len(want)] {
			got[e] = true
		}
		require.Equal(t, want, got, "run %d: the selected decks' misses come first, got %v", run, entries[:len(want)])
	}
}
