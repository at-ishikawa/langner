package quiz

import (
	"math/rand"
	"sort"
	"time"

	"github.com/at-ishikawa/langner/internal/notebook"
)

// Review priority bands of a quiz session, most urgent first.
const (
	// bandMissed holds cards whose newest log in the session's series is a
	// wrong answer: missed yesterday, they are due again today.
	bandMissed = iota
	// bandReview holds the other studied cards — due reviews.
	bandReview
	// bandUnstudied holds cards with no log in the series yet.
	bandUnstudied
)

// reviewPriority ranks one card: by band, then by score (higher first).
type reviewPriority struct {
	band  int
	score float64
}

// priorityOf ranks a card from its series schedule. A missed card scores by
// whole days overdue, so the longest-overdue miss comes first. A due review
// scores by days overdue relative to its interval, so a 1-day card one day late
// comes before a 30-day card one day late. Whole days make cards that fell due
// on the same day tie, so shuffling still varies their order.
func priorityOf(state notebook.ReviewState, now time.Time) reviewPriority {
	if !state.Studied {
		return reviewPriority{band: bandUnstudied}
	}
	overdue := state.OverdueDays(now)
	if state.Missed {
		return reviewPriority{band: bandMissed, score: float64(overdue)}
	}
	return reviewPriority{band: bandReview, score: float64(overdue) / float64(max(state.IntervalDays, 1))}
}

// orderByReviewPriority puts a session's due cards in review-priority order:
// missed cards, then the other due reviews, then never-studied cards (see
// priorityOf). stateOf reads a card's schedule from the series its loader
// checked it is due in. With shuffle, cards that tie are shuffled, so sessions
// still vary; without it (test mode), ties keep the loader's order. It is the
// one session order of Word → Meaning, Meaning → Word and Word → Sentence.
func orderByReviewPriority[T any](cards []T, stateOf func(T) notebook.ReviewState, now time.Time, shuffle bool) {
	type ranked struct {
		card     T
		priority reviewPriority
	}
	items := make([]ranked, len(cards))
	for i, c := range cards {
		items[i] = ranked{card: c, priority: priorityOf(stateOf(c), now)}
	}
	if shuffle {
		rand.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i].priority, items[j].priority
		if a.band != b.band {
			return a.band < b.band
		}
		return a.score > b.score
	})
	for i, it := range items {
		cards[i] = it.card
	}
}

// cardSeriesState returns the schedule of card's quizType series, found by
// cardSeriesKey (the key saveCardResult writes under) in index — the card's
// notebook histories. A card with no entry is unstudied.
func cardSeriesState(index notebook.ExpressionIndex, card Card, quizType notebook.QuizType) notebook.ReviewState {
	expr := cardSeries(index, card)
	if expr == nil {
		return notebook.ReviewState{}
	}
	return expr.ReviewState(quizType)
}

// reverseCardSeriesState is cardSeriesState for a Meaning → Word card, found by
// reverseCardSeriesKey (the key SaveReverseResultInfo writes under).
func reverseCardSeriesState(index notebook.ExpressionIndex, card ReverseCard) notebook.ReviewState {
	senseID, expression, originalExpression := reverseCardSeriesKey(card)
	expr := index.Find(senseID, expression, originalExpression)
	if expr == nil {
		return notebook.ReviewState{}
	}
	return expr.ReviewState(notebook.QuizTypeReverse)
}

// notebookIndexes builds each notebook's ExpressionIndex once, on first use.
type notebookIndexes struct {
	histories map[string][]notebook.LearningHistory
	built     map[string]notebook.ExpressionIndex
}

func newNotebookIndexes(histories map[string][]notebook.LearningHistory) *notebookIndexes {
	return &notebookIndexes{histories: histories, built: make(map[string]notebook.ExpressionIndex)}
}

func (n *notebookIndexes) of(notebookID string) notebook.ExpressionIndex {
	index, ok := n.built[notebookID]
	if !ok {
		index = notebook.NewExpressionIndex(n.histories[notebookID])
		n.built[notebookID] = index
	}
	return index
}
