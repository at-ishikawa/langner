package quiz

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// Word → Sentence: the learner is shown a word and its notebook meaning and
// writes their own sentence that uses it. A word is offered only after it was
// answered correctly at least once in Word → Meaning, and it is scheduled on
// its own "sentence" series (QuizTypeSentence), so a usage miss never touches
// the word's Word → Meaning progress.

// SentenceReviewCounts counts the words due in Word → Sentence: all of them
// (Due) and those left once the session's Word → Meaning part (WithoutStandard),
// Meaning → Word part (WithoutReverse) or both (WithoutBoth) took theirs — a
// word is asked in one mode per session.
type SentenceReviewCounts struct {
	Due             int
	WithoutStandard int
	WithoutReverse  int
	WithoutBoth     int
}

// cardSeries returns the learning-history entry that holds card's series (each
// quiz type's logs), looked up by cardSeriesKey — the key saveCardResult writes
// under — or nil. history indexes the card's notebook histories
// (notebook.ExpressionIndex finds the entry FindExpressionInHistories, the write
// side's lookup, finds).
func cardSeries(history notebook.ExpressionIndex, card Card) *notebook.LearningHistoryExpression {
	senseID, expression, originalExpression := cardSeriesKey(card)
	return history.Find(senseID, expression, originalExpression)
}

// sentenceDue is THE Word → Sentence eligibility rule, used by the quiz loader
// and the start-screen counts: the word has a correct Word → Meaning answer, is
// not excluded from Word → Sentence, and its sentence series is due.
func sentenceDue(history notebook.ExpressionIndex, card Card) bool {
	expr := cardSeries(history, card)
	if expr == nil || expr.SkippedAt.IsSkipped(notebook.QuizTypeSentence) || !expr.HasCorrectStandardAnswer() {
		return false
	}
	return expr.NeedsReview(notebook.QuizTypeSentence)
}

// LoadSentenceCards returns the Word → Sentence cards of the notebooks (and
// sections) the learner picked. excludeStandard / excludeReverse leave out every
// word the session's Word → Meaning / Meaning → Word part asks (loaded with
// includeUnstudied, like those parts), so one session asks a word in one mode
// only: a sentence prompt shows the word (the answer of Meaning → Word) and its
// feedback reveals the meaning (the answer of Word → Meaning).
func (s *Service) LoadSentenceCards(userID int64, notebookIDs []string, includeUnstudied bool, sectionTitlesByID map[string][]string, excludeStandard, excludeReverse bool) ([]Card, error) {
	exclude := make(map[string]struct{})
	if excludeStandard {
		standard, err := s.LoadCards(userID, notebookIDs, includeUnstudied, sectionTitlesByID)
		if err != nil {
			return nil, err
		}
		for _, c := range standard {
			for _, k := range standardCardWordKeys(c) {
				exclude[k] = struct{}{}
			}
		}
	}
	if excludeReverse {
		reverse, _, err := s.loadReverseCards(userID, notebookIDs, false, includeUnstudied, sectionTitlesByID, nil)
		if err != nil {
			return nil, err
		}
		for _, c := range reverse {
			for _, k := range reverseCardWordKeys(c) {
				exclude[k] = struct{}{}
			}
		}
	}
	cards, _, err := s.loadSentenceCards(userID, notebookIDs, sectionTitlesByID, exclude)
	return cards, err
}

// loadSentenceCards builds every word of the notebooks as a Word → Meaning card
// (no Word → Meaning due filter), keeps those sentenceDue under the user's
// histories and not in exclude (standardCardWordKeys), and puts them in review
// priority order of their sentence series. It also returns the histories it
// read.
func (s *Service) loadSentenceCards(userID int64, notebookIDs []string, sectionTitlesByID map[string][]string, exclude map[string]struct{}) ([]Card, map[string][]notebook.LearningHistory, error) {
	reader, err := s.newReader()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to initialize notebook reader: %w", err)
	}
	histories, err := s.loadHistoriesForNotebooks(userID, notebookIDs...)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load learning histories: %w", err)
	}
	all, err := s.buildCards(reader, userID, notebookIDs, nil, true, sectionTitlesByID)
	if err != nil {
		return nil, nil, err
	}
	indexes := newNotebookIndexes(histories)
	cards := make([]Card, 0, len(all))
	for _, c := range all {
		if !sentenceDue(indexes.of(c.NotebookName), c) || inWordKeys(exclude, standardCardWordKeys(c)) {
			continue
		}
		cards = append(cards, c)
	}
	orderByReviewPriority(cards, func(c Card) notebook.ReviewState {
		return cardSeriesState(indexes.of(c.NotebookName), c, notebook.QuizTypeSentence)
	}, time.Now(), !s.disableShuffle)
	return cards, histories, nil
}

func inWordKeys(set map[string]struct{}, keys []string) bool {
	for _, k := range keys {
		if _, ok := set[k]; ok {
			return true
		}
	}
	return false
}

// ResolveSentenceCardsForBatch rebuilds the Word → Sentence card of each note
// (see ResolveCardsForBatch), from the same loader StartSentenceQuiz uses.
func (s *Service) ResolveSentenceCardsForBatch(userID int64, notes []*notebook.NoteRecord, originNotebookIDs []string) ([]Card, []error, map[string][]notebook.LearningHistory) {
	histories := make(map[string][]notebook.LearningHistory)
	cards, errs := resolveByNotes(notes, originNotebookIDs,
		func(nbIDs []string) ([]Card, error) {
			cards, loaded, err := s.loadSentenceCards(userID, nbIDs, nil, nil)
			for id, h := range loaded {
				histories[id] = h
			}
			return cards, err
		},
		func(c Card) string { return c.ID }, func(c Card) string { return c.NotebookName })
	return cards, errs, histories
}

// GradeSentenceAnswerBatch grades Word → Sentence answers with ONE model
// request (inference.Client.GradeSentences). An empty sentence is a miss,
// graded without the model. Results are in input order. A response that can't
// be mapped back to the answers is inference.ErrMalformedResponse, so the
// caller can fall back to grading the answers one by one.
func (s *Service) GradeSentenceAnswerBatch(ctx context.Context, userID int64, cards []Card, sentences []string, responseTimes []int64) ([]GradeResult, error) {
	results := make([]GradeResult, len(cards))
	reqs := make([]inference.GradeSentenceRequest, 0, len(cards))
	reqIdx := make([]int, 0, len(cards))
	for i := range cards {
		if strings.TrimSpace(sentences[i]) == "" {
			results[i] = emptyAnswerGrade(sentences[i])
			continue
		}
		reqs = append(reqs, inference.GradeSentenceRequest{
			Word:           cards[i].Entry,
			Meaning:        cards[i].referenceMeaning(),
			Sentence:       strings.TrimSpace(sentences[i]),
			ResponseTimeMs: responseTimes[i],
		})
		reqIdx = append(reqIdx, i)
	}
	if len(reqs) == 0 {
		return results, nil
	}

	ctx, cancel := context.WithTimeout(ctx, interactiveGradeTimeout)
	defer cancel()
	client, err := s.clientResolver.ResolveClient(ctx, userID)
	if err != nil {
		return nil, err
	}
	graded, err := client.GradeSentences(ctx, reqs)
	if err != nil {
		return nil, fmt.Errorf("grade sentences: %w", err)
	}
	if len(graded) != len(reqs) {
		return nil, fmt.Errorf("sentence grading returned %d results for %d sentences: %w", len(graded), len(reqs), inference.ErrMalformedResponse)
	}
	grader := inference.DescribeGrader(client)
	for k, g := range graded {
		results[reqIdx[k]] = sentenceGradeResult(g, reqs[k].Sentence, grader)
	}
	return results, nil
}

// GradeSentenceAnswer grades one Word → Sentence answer (a batch of one). It is
// the per-answer fallback of a malformed batch and the Relearn grader.
func (s *Service) GradeSentenceAnswer(ctx context.Context, userID int64, card Card, sentence string, responseTimeMs int64) (GradeResult, error) {
	results, err := s.GradeSentenceAnswerBatch(ctx, userID, []Card{card}, []string{sentence}, []int64{responseTimeMs})
	if err != nil {
		return GradeResult{}, err
	}
	return results[0], nil
}

// sentenceGradeResult turns a model grade into a GradeResult. Quality follows
// the verdict (a miss is QualityWrong; a correct usage is 3–5, 4 when the model
// gave none), and a missing correction means the sentence needed none.
// Grading keeps the model's verdict and grader.
func sentenceGradeResult(g inference.GradeSentenceResponse, sentence string, grader inference.GraderInfo) GradeResult {
	quality := g.Quality
	switch {
	case !g.Correct:
		quality = int(notebook.QualityWrong)
	case quality == 0:
		quality = int(notebook.QualityCorrect)
	case quality < int(notebook.QualityCorrectSlow):
		quality = int(notebook.QualityCorrectSlow)
	case quality > int(notebook.QualityCorrectFast):
		quality = int(notebook.QualityCorrectFast)
	}
	corrected := strings.TrimSpace(g.CorrectedSentence)
	if corrected == "" {
		corrected = sentence
	}
	reason := strings.TrimSpace(g.Reason)
	return GradeResult{
		Correct:           g.Correct,
		Reason:            reason,
		Quality:           quality,
		CorrectedSentence: corrected,
		GrammarNote:       strings.TrimSpace(g.GrammarNote),
		Grading:           Grading{Answer: sentence, By: learning.GradedByModel, Correct: g.Correct, Reason: reason, Grader: grader},
	}
}

// SaveSentenceResultInfo saves a Word → Sentence attempt under the word's
// sentence series and returns it (see SaveResultInfo).
func (s *Service) SaveSentenceResultInfo(ctx context.Context, userID int64, card Card, result GradeResult, responseTimeMs int64) (SavedAttempt, error) {
	return s.saveCardResult(ctx, userID, card, result, responseTimeMs, notebook.QuizTypeSentence)
}

// sentenceReviewCounts counts the sentence keys, and those not among the
// standard / reverse keys of the same notebook or section.
func sentenceReviewCounts(sentence, standard, reverse map[string]struct{}) SentenceReviewCounts {
	counts := SentenceReviewCounts{Due: len(sentence)}
	for k := range sentence {
		_, inStandard := standard[k]
		_, inReverse := reverse[k]
		if !inStandard {
			counts.WithoutStandard++
		}
		if !inReverse {
			counts.WithoutReverse++
		}
		if !inStandard && !inReverse {
			counts.WithoutBoth++
		}
	}
	return counts
}

// sentenceCardFor is the card identity (sense id and names) a notebook note is
// quizzed under, for counting it with sentenceDue the way the loader serves it.
func sentenceCardFor(note *notebook.Note) Card {
	if note.Definition == "" {
		return Card{ID: note.ID, Entry: note.Expression}
	}
	return Card{ID: note.ID, Entry: note.Definition, OriginalEntry: note.Expression}
}

// storySentenceKeys returns the lowercased entry of every story word due in
// Word → Sentence — the same keys as storyDefinitionKeys. Like the card loader
// (FilterStoryNotebooks), a scene without prose or dialogue has no cards.
func storySentenceKeys(stories []notebook.StoryNotebook, histories []notebook.LearningHistory) map[string]struct{} {
	index := notebook.NewExpressionIndex(histories)
	seen := make(map[string]struct{})
	for _, story := range stories {
		for _, scene := range story.Scenes {
			if len(scene.Conversations) == 0 && len(scene.Statements) == 0 {
				continue
			}
			for i := range scene.Definitions {
				card := sentenceCardFor(&scene.Definitions[i])
				if sentenceDue(index, card) {
					seen[strings.ToLower(card.Entry)] = struct{}{}
				}
			}
		}
	}
	return seen
}

// flashcardSentenceKeys is storySentenceKeys for flashcard notebooks.
func flashcardSentenceKeys(notebooks []notebook.FlashcardNotebook, histories []notebook.LearningHistory) map[string]struct{} {
	index := notebook.NewExpressionIndex(histories)
	seen := make(map[string]struct{})
	for _, nb := range notebooks {
		for i := range nb.Cards {
			card := sentenceCardFor(&nb.Cards[i])
			if sentenceDue(index, card) {
				seen[strings.ToLower(card.Entry)] = struct{}{}
			}
		}
	}
	return seen
}

// definitionSentenceKeys is storySentenceKeys for a definitions book, keyed like
// definitionNoteKeys (the note's expression). Like loadDefinitionCards, a family
// concept is one card under its head; its other members are skipped.
func definitionSentenceKeys(defs map[string]map[string][]notebook.Note, histories []notebook.LearningHistory, conceptHeads map[string]string) map[string]struct{} {
	index := notebook.NewExpressionIndex(histories)
	seen := make(map[string]struct{})
	for _, sceneDefs := range defs {
		for _, notes := range sceneDefs {
			for i := range notes {
				note := &notes[i]
				if note.Meaning == "" {
					continue
				}
				card := sentenceCardFor(note)
				if head, ok := conceptHeads[note.Expression]; ok {
					if head != note.Expression {
						continue
					}
					card.ConceptHead = head
				}
				if sentenceDue(index, card) {
					seen[strings.ToLower(note.Expression)] = struct{}{}
				}
			}
		}
	}
	return seen
}
