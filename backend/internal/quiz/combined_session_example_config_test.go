package quiz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/inference"
)

func standardEntries(cards []Card) []string {
	var out []string
	for _, c := range cards {
		out = append(out, c.Entry)
	}
	return out
}

func reverseExpressions(cards []ReverseCard) []string {
	var out []string
	for _, c := range cards {
		out = append(out, c.Expression)
	}
	return out
}

func summaryFor(t *testing.T, summaries []NotebookSummary, id string) NotebookSummary {
	t.Helper()
	for _, s := range summaries {
		if s.NotebookID == id {
			return s
		}
	}
	t.Fatalf("notebook %q not in summaries", id)
	return NotebookSummary{}
}

// TestExampleData_CombinedSessionAsksEachWordOnce drives a Standard + Reverse
// session over the example "two-way" notebook through the real example config:
// the start screen's combined count, the Standard cards (LoadCards) and the
// Reverse cards (LoadReverseCardsExcludingStandard) that the frontend asks in
// one session. A word due in both directions must be asked in Standard only —
// asking it both ways leaks each direction's answer into the other — and the
// combined count must equal the number of cards the session asks.
func TestExampleData_CombinedSessionAsksEachWordOnce(t *testing.T) {
	// Shuffle on: with it off the flashcard reverse loader skips its due check
	// (an e2e convenience), and this test is about what is due.
	svc := newExampleServiceWithShuffle(t, t.TempDir(), false)
	notebooks := []string{"two-way"}

	// Fresh history with unstudied words included: every word is due both
	// ways, so all of them are asked in Standard and none in Reverse. "racked
	// up" is matched across directions although the Standard card shows its
	// dictionary form "rack up".
	standard, err := svc.LoadCards(0, notebooks, true, nil)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"take a rain check", "call the shots", "make ends meet", "rack up"}, standardEntries(standard))
	reverse, err := svc.LoadReverseCardsExcludingStandard(0, notebooks, true, nil)
	require.NoError(t, err)
	assert.Empty(t, reverse, "a word due both ways must not be asked in Reverse too")

	summaries, err := svc.LoadNotebookSummaries(0, true)
	require.NoError(t, err)
	s := summaryFor(t, summaries, "two-way")
	assert.Equal(t, 4, s.ReviewCount)
	assert.Equal(t, 4, s.ReverseReviewCount)
	assert.Equal(t, 4, s.CombinedReviewCount, "a word due both ways is one word in the session")

	// Answer "take a rain check" correctly in Standard (saved through the real
	// write path): it is no longer due in Standard but is due in Reverse, so the
	// next combined session asks it in Reverse.
	rainCheck := standard[0]
	for _, c := range standard {
		if c.Entry == "take a rain check" {
			rainCheck = c
		}
	}
	require.NoError(t, svc.SaveResult(context.Background(), 0, rainCheck,
		GradeResult{Correct: true, Quality: 4, Classification: string(inference.ClassificationSameWord)}, 1000))

	standard, err = svc.LoadCards(0, notebooks, true, nil)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"call the shots", "make ends meet", "rack up"}, standardEntries(standard))
	reverse, err = svc.LoadReverseCardsExcludingStandard(0, notebooks, true, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"take a rain check"}, reverseExpressions(reverse))

	// The plain Reverse quiz is unchanged: it still serves every reverse-due word.
	allReverse, err := svc.LoadReverseCards(0, notebooks, false, true, nil)
	require.NoError(t, err)
	assert.Len(t, allReverse, 4)

	summaries, err = svc.LoadNotebookSummaries(0, true)
	require.NoError(t, err)
	s = summaryFor(t, summaries, "two-way")
	assert.Equal(t, 3, s.ReviewCount)
	assert.Equal(t, 4, s.ReverseReviewCount)
	assert.Equal(t, len(standard)+len(reverse), s.CombinedReviewCount, "the combined count is what the session asks")

	// Per-section counts follow the same rule; a section narrows both directions.
	sectionCounts := map[string]int{}
	for _, sec := range s.Sections {
		sectionCounts[sec.Title] = sec.CombinedReviewCount
	}
	assert.Equal(t, map[string]int{"Plans": 2, "Money": 2}, sectionCounts)
	plans := map[string][]string{"two-way": {"Plans"}}
	standard, err = svc.LoadCards(0, notebooks, true, plans)
	require.NoError(t, err)
	reverse, err = svc.LoadReverseCardsExcludingStandard(0, notebooks, true, plans)
	require.NoError(t, err)
	assert.Equal(t, []string{"call the shots"}, standardEntries(standard))
	assert.Equal(t, []string{"take a rain check"}, reverseExpressions(reverse))
}

func TestCountUnion(t *testing.T) {
	set := func(keys ...string) map[string]struct{} {
		m := map[string]struct{}{}
		for _, k := range keys {
			m[k] = struct{}{}
		}
		return m
	}
	tests := []struct {
		name string
		a, b map[string]struct{}
		want int
	}{
		{"both empty", set(), set(), 0},
		{"disjoint", set("a"), set("b", "c"), 3},
		{"overlap counted once", set("a", "b"), set("b", "c"), 3},
		{"identical", set("a", "b"), set("a", "b"), 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, countUnion(tt.a, tt.b))
		})
	}
}

func TestCardWordKeys_SameWordShareAKey(t *testing.T) {
	tests := []struct {
		name     string
		standard Card
		reverse  ReverseCard
		shared   bool
	}{
		{"same sense id", Card{ID: "s1", Entry: "x"}, ReverseCard{ID: "s1", Expression: "y"}, true},
		{"inflected form", Card{Entry: "rack up", OriginalEntry: "racked up"}, ReverseCard{Expression: "racked up", AltForm: "rack up"}, true},
		{"case-insensitive", Card{Entry: "Break the ice"}, ReverseCard{Expression: "break the ice"}, true},
		{"concept head", Card{Entry: "cardiograph", ConceptHead: "cardiograph"}, ReverseCard{Expression: "cardiogram", ConceptHead: "cardiograph"}, true},
		{"different words", Card{ID: "s1", Entry: "break the ice"}, ReverseCard{ID: "s2", Expression: "lose one's temper"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys := map[string]struct{}{}
			for _, k := range standardCardWordKeys(tt.standard) {
				keys[k] = struct{}{}
			}
			shared := false
			for _, k := range reverseCardWordKeys(tt.reverse) {
				if _, ok := keys[k]; ok {
					shared = true
				}
			}
			assert.Equal(t, tt.shared, shared)
		})
	}
}
