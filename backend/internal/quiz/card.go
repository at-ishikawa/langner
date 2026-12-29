package quiz

import (
	"strings"
	"time"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// WordOriginPart holds a resolved etymology origin with full details.
type WordOriginPart struct {
	Origin   string
	Type     string
	Language string
	Meaning  string
	// FieldSources is where the origin's meaning / note came from (the
	// origin's resolved sources); nil for the author's own.
	FieldSources map[string]notebook.Attribution
}

// WordDetail holds rich metadata about a word.
type WordDetail struct {
	Origin        string
	Pronunciation string
	PartOfSpeech  string
	Synonyms      []string
	Antonyms      []string
	Memo          string
	// Note is the definition's own note (e.g. a "Link: …" sentence on how the
	// word got its meaning from its root), as written.
	Note        string
	OriginParts []WordOriginPart
	// FieldSources is where the word's fields (meaning, origin, …) came
	// from, keyed by field; nil for the author's own writing. Display only.
	FieldSources map[string]notebook.Attribution
}

// Card represents a single quiz card shared between CLI and RPC.
type Card struct {
	// ID is the stable source-entry identity (Note.ID) this card was built
	// from. Routes the learning-log write/read; empty for legacy id-less
	// source entries.
	ID            string
	NotebookName  string
	StoryTitle    string
	SceneTitle    string
	Entry         string // expression or definition form shown to user (Note.Definition if set, else Note.Expression)
	OriginalEntry string // original expression form (Note.Expression); empty if same as Entry
	Meaning       string
	Examples      []Example
	Contexts      []inference.Context
	WordDetail    WordDetail
	Images        []string

	// ConceptHead names the head expression of the definitions concept this
	// card belongs to, or "" when the card isn't a concept member. When set,
	// ConceptMembers lists all member expressions (head included) in YAML
	// declaration order, and ConceptMeaning carries the concept's umbrella
	// meaning — used as the grader target in standard quizzes.
	ConceptHead    string
	ConceptMembers []string
	ConceptMeaning string
}

// referenceMeaning returns the notebook's stored meaning that is the single
// authoritative ground truth for grading this card: the card's own meaning, or
// the concept umbrella meaning when the card represents a concept and carries no
// per-member meaning. This is the value passed to the grader as the ONLY thing a
// user's answer is judged against, and surfaced verbatim as the expected answer
// in feedback — so the grader can never substitute its own definition.
func (c Card) referenceMeaning() string {
	if strings.TrimSpace(c.Meaning) != "" {
		return c.Meaning
	}
	return c.ConceptMeaning
}

// Example is a usage sentence for a card.
type Example struct {
	Text    string
	Speaker string // empty for flashcards
	// Highlight names the exact surface word/phrase to bold in the standard
	// quiz and mask in the reverse quiz, carried through from the note's
	// per-example highlight. Empty falls back to matching each lemma as an
	// exact whole word (see the frontend highlight helper and maskWord); an
	// inflected/irregular form the lemma can't match requires a Highlight.
	Highlight string
	// Source is where the sentence came from, resolved against the sources
	// its notebook family declares; nil for the author's own sentence.
	// Display only: it never affects grading.
	Source *notebook.Attribution
}

// noteExamples converts a note's examples into card examples, resolving each
// example's source with sources.
func noteExamples(examples notebook.Examples, sources notebook.SourceResolver) []Example {
	var out []Example
	for _, ex := range examples {
		out = append(out, Example{Text: ex.Text, Highlight: ex.Highlight, Source: sources.Resolve(ex.Source)})
	}
	return out
}

// NotebookSummary holds display info for one notebook.
type NotebookSummary struct {
	NotebookID                  string
	Name                        string
	ReviewCount                 int
	ReverseReviewCount          int
	EtymologyReviewCount        int
	EtymologyReverseReviewCount int
	GrammarReviewCount          int
	// SentenceReviewCounts are the Word → Sentence counts (see
	// SentenceReviewCounts).
	SentenceReviewCounts SentenceReviewCounts
	// CombinedReviewCount is how many distinct words a Standard + Reverse
	// session asks: words due in either direction, a word due both ways
	// counted once (it is asked in one direction only — see
	// Service.LoadReverseCardsExcludingStandard).
	CombinedReviewCount int
	// VocabularyCount is the STRUCTURAL number of vocabulary entries the
	// notebook has (definitions in a definitions book, scene definitions
	// across a story/journal, or flashcard cards) — how many words COULD be
	// quizzed, independent of spaced-repetition/studied state. Unlike
	// ReviewCount it does not vary with the "Include unstudied" toggle.
	// Grammar summaries are 0. The Vocabulary tab lists a notebook iff this
	// is > 0, dropping grammar-only and definition-less journal rows.
	VocabularyCount int
	LatestDate      time.Time
	Kind            string
	// HasContent is true when any scene in the notebook has statements or
	// conversations — i.e., there is prose/dialogue to read, not just flashcards.
	HasContent bool
	// Sections lists the per-section summaries (story events for vocabulary,
	// session titles for etymology) in document order. Empty for flashcards
	// and definitions-only books that have no section hierarchy.
	Sections []NotebookSectionSummary
}

// NotebookSectionSummary describes a single section within a notebook with
// per-mode review counts so the start screen can show counts both per
// section and per-notebook.
type NotebookSectionSummary struct {
	Title                       string
	ReviewCount                 int
	ReverseReviewCount          int
	EtymologyReviewCount        int
	EtymologyReverseReviewCount int
	GrammarReviewCount          int
	CombinedReviewCount         int
	SentenceReviewCounts        SentenceReviewCounts
}

// GradeResult holds the outcome of grading a user's answer.
type GradeResult struct {
	Correct        bool
	Reason         string
	Quality        int
	Classification string // inference classification (e.g., "same_word", "synonym", "wrong")
	// CorrectedSentence and GrammarNote are the grammar corrections of a
	// Word → Sentence answer (Correct is its usage verdict); empty for every
	// other quiz type.
	CorrectedSentence string
	GrammarNote       string
	// Grading is how the answer was graded, recorded with the saved attempt
	// (answer_grades). Every grader fills it.
	Grading Grading
}

// Grading is how one answer was graded: by the model, or by a deterministic
// rule that settled it without asking the model (learning.GradedBy*).
type Grading struct {
	Answer string
	// FirstAnswer is a Meaning → Word answer the grader called a synonym,
	// before the learner's retry (Answer).
	FirstAnswer string
	By          string
	// Correct, Classification and Reason are the grader's own verdict, before
	// any app rule (a synonym accepted on retry) or text the app adds to the
	// reason shown.
	Correct        bool
	Classification string
	Reason         string
	// Grader is the provider, model and prompt version when By is
	// learning.GradedByModel.
	Grader inference.GraderInfo
}

// NotFoundError is returned when a requested notebook does not exist.
type NotFoundError struct {
	NotebookID string
}

func (e *NotFoundError) Error() string {
	return "notebook " + e.NotebookID + " not found"
}
