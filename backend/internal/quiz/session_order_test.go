package quiz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/at-ishikawa/langner/internal/notebook"
)

func TestOrderByReviewPriority(t *testing.T) {
	now := time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)
	daysAgo := func(d int) time.Time { return now.Add(-time.Duration(d)*24*time.Hour - time.Hour) }
	states := map[string]notebook.ReviewState{
		"missed yesterday":     {Studied: true, Missed: true, LearnedAt: daysAgo(1), IntervalDays: 1},
		"missed 3 days ago":    {Studied: true, Missed: true, LearnedAt: daysAgo(3), IntervalDays: 1},
		"30-day, 1 day late":   {Studied: true, LearnedAt: daysAgo(31), IntervalDays: 30},
		"1-day, 1 day late":    {Studied: true, LearnedAt: daysAgo(2), IntervalDays: 1},
		"due today":            {Studied: true, LearnedAt: daysAgo(7), IntervalDays: 7},
		"break the ice":        {},
		"spill the beans":      {},
		"missed, low quality":  {Studied: true, Missed: true, LearnedAt: daysAgo(1), IntervalDays: 1},
		"missed earlier today": {Studied: true, Missed: true, LearnedAt: now.Add(-2 * time.Hour), IntervalDays: 1},
	}
	stateOf := func(c string) notebook.ReviewState { return states[c] }

	tests := []struct {
		name  string
		cards []string
		// want lists the bands in order; the cards within one band may come in
		// any order.
		want [][]string
	}{
		{
			name: "missed, then due reviews by relative lateness, then unstudied",
			cards: []string{
				"break the ice", "due today", "missed yesterday", "30-day, 1 day late",
				"spill the beans", "1-day, 1 day late", "missed 3 days ago",
			},
			want: [][]string{
				{"missed 3 days ago"},
				{"missed yesterday"},
				{"1-day, 1 day late"},
				{"30-day, 1 day late"},
				{"due today"},
				{"break the ice", "spill the beans"},
			},
		},
		{
			name:  "misses of the same day tie, a miss not yet a day old comes after them",
			cards: []string{"missed earlier today", "missed, low quality", "due today", "missed yesterday"},
			want: [][]string{
				{"missed yesterday", "missed, low quality"},
				{"missed earlier today"},
				{"due today"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for run := 0; run < 50; run++ {
				got := append([]string(nil), tt.cards...)
				orderByReviewPriority(got, stateOf, now, true)
				var gotBands [][]string
				i := 0
				for _, band := range tt.want {
					gotBands = append(gotBands, got[i:i+len(band)])
					i += len(band)
				}
				for b := range tt.want {
					assert.ElementsMatch(t, tt.want[b], gotBands[b], "band %d of %v", b, got)
				}
			}
		})
	}
}

func TestOrderByReviewPriority_NoShuffleKeepsLoaderOrderWithinBand(t *testing.T) {
	now := time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)
	missed := notebook.ReviewState{Studied: true, Missed: true, LearnedAt: now.Add(-25 * time.Hour), IntervalDays: 1}
	states := map[string]notebook.ReviewState{
		"break the ice": {}, "spill the beans": {}, "under the weather": {},
		"piece of cake": missed, "hit the sack": missed,
	}
	got := []string{"break the ice", "piece of cake", "spill the beans", "hit the sack", "under the weather"}

	orderByReviewPriority(got, func(c string) notebook.ReviewState { return states[c] }, now, false)

	assert.Equal(t, []string{"piece of cake", "hit the sack", "break the ice", "spill the beans", "under the weather"}, got)
}

func TestPriorityOf(t *testing.T) {
	now := time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		state notebook.ReviewState
		want  reviewPriority
	}{
		{name: "unstudied", state: notebook.ReviewState{}, want: reviewPriority{band: bandUnstudied}},
		{
			name:  "missed scores by days overdue",
			state: notebook.ReviewState{Studied: true, Missed: true, LearnedAt: now.Add(-73 * time.Hour), IntervalDays: 1},
			want:  reviewPriority{band: bandMissed, score: 2},
		},
		{
			name:  "review scores by days overdue over its interval",
			state: notebook.ReviewState{Studied: true, LearnedAt: now.Add(-(34*24 + 1) * time.Hour), IntervalDays: 30},
			want:  reviewPriority{band: bandReview, score: 4.0 / 30},
		},
		{
			name:  "review with no interval divides by one day",
			state: notebook.ReviewState{Studied: true, LearnedAt: now.Add(-49 * time.Hour)},
			want:  reviewPriority{band: bandReview, score: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, priorityOf(tt.state, now))
		})
	}
}
