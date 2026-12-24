package inference

import (
	"context"
	"errors"
)

//go:generate mockgen -source=interface.go -destination=../mocks/inference/mock_client.go -package=mock_inference

// ErrMalformedResponse indicates the model returned a response that could not
// be parsed or mapped back to the request — e.g. non-JSON output, or a batch
// array whose length does not match the number of items sent. Batch graders
// return it (wrapped) so callers can fall back to grading each item
// individually. It is deliberately distinct from transport failures (network,
// HTTP 429 / RESOURCE_EXHAUSTED): a rate-limited batch must NOT trigger an
// N-call fallback that would re-burst the same quota.
var ErrMalformedResponse = errors.New("malformed inference response")

// Client interface defines the methods for AI inference operations
type Client interface {
	AnswerMeanings(ctx context.Context, params AnswerMeaningsRequest) (AnswerMeaningsResponse, error)
	ValidateWordForm(ctx context.Context, params ValidateWordFormRequest) (ValidateWordFormResponse, error)
	// ValidateWordFormBatch classifies several reverse-quiz answers in a SINGLE
	// model request (one prompt listing all items). It returns one result per
	// input, each carrying the Index (0..len(params)-1) of the request item it
	// grades. The results are NOT guaranteed to be in input order — some models
	// (e.g. Gemini) reorder the array — so callers MUST map each result back to
	// its request by Index, never by slice position. This collapses a batch
	// submit's N concurrent grading calls into one, which is what keeps a
	// 10-answer submit from bursting past a provider's per-minute request quota.
	// Implementations MUST return ErrMalformedResponse (wrapped) when the
	// response cannot be parsed or its length does not match len(params).
	ValidateWordFormBatch(ctx context.Context, params []ValidateWordFormRequest) ([]ValidateWordFormResponse, error)
	LookupWord(ctx context.Context, params LookupWordRequest) (LookupWordResponse, error)
	GradeCorrection(ctx context.Context, params GradeCorrectionRequest) (GradeCorrectionResponse, error)
	// GradeSentences grades several Word → Sentence answers in a SINGLE model
	// request. It returns one result per input, IN INPUT ORDER (the model
	// echoes each item's index and the implementation maps results back by
	// it). Implementations MUST return ErrMalformedResponse (wrapped) when the
	// response cannot be parsed, or its indices don't cover every input
	// exactly once.
	GradeSentences(ctx context.Context, params []GradeSentenceRequest) ([]GradeSentenceResponse, error)
}

// GradeSentenceRequest is one Word → Sentence answer: the learner was shown
// Word and its notebook Meaning and wrote Sentence using the word.
type GradeSentenceRequest struct {
	Word           string `json:"word"`
	Meaning        string `json:"meaning"`
	Sentence       string `json:"sentence"`
	ResponseTimeMs int64  `json:"response_time_ms,omitempty"`
}

// GradeSentenceResponse holds the two separate results of grading a sentence.
// Correct and Reason are the usage verdict: the word is used in the sense of
// its notebook meaning, in a meaningful sentence. CorrectedSentence and
// GrammarNote are the grammar corrections of the rest of the sentence, which
// never decide Correct.
type GradeSentenceResponse struct {
	// Index echoes the input item's index (0..len(params)-1).
	Index int `json:"index"`
	// Analysis is the model's reasoning, written before its verdict so the
	// verdict follows from it. It is not shown to the learner.
	Analysis string `json:"analysis"`
	Correct  bool   `json:"correct"`
	Reason   string `json:"reason"`
	// CorrectedSentence is the sentence with its grammar and spelling fixed;
	// the sentence itself when nothing needs fixing.
	CorrectedSentence string `json:"corrected_sentence"`
	// GrammarNote explains the corrections; empty when there are none.
	GrammarNote string `json:"grammar_note"`
	Quality     int    `json:"quality"`
}

// GradeCorrectionRequest holds parameters for grading a grammar correction.
// The user is shown a sentence containing an incorrect span and asked to fix
// it; their answer may be just the corrected span or the whole rewritten
// sentence.
type GradeCorrectionRequest struct {
	Sentence       string `json:"sentence"`                   // full entry text shown to the user
	Incorrect      string `json:"incorrect"`                  // the erroneous span
	Correct        string `json:"correct"`                    // the expected corrected span
	UserAnswer     string `json:"user_answer"`                // the user's correction
	Note           string `json:"note,omitempty"`             // optional grammar explanation
	ResponseTimeMs int64  `json:"response_time_ms,omitempty"` // for quality assessment
}

// GradeCorrectionResponse holds the result of grading a grammar correction.
type GradeCorrectionResponse struct {
	Correct bool   `json:"correct"` // whether the user's answer fixes the mistake
	Reason  string `json:"reason"`  // brief explanation of the grade
	Quality int    `json:"quality"` // 1-5 SM-2 quality based on correctness + response time
}

// LookupWordRequest holds parameters for looking up a word definition
type LookupWordRequest struct {
	Word    string `json:"word"`
	Context string `json:"context,omitempty"`
}

// LookupWordDefinition represents a single dictionary-style definition from AI
type LookupWordDefinition struct {
	PartOfSpeech  string   `json:"part_of_speech"`
	Definition    string   `json:"definition"`
	Pronunciation string   `json:"pronunciation,omitempty"`
	Examples      []string `json:"examples,omitempty"`
	Synonyms      []string `json:"synonyms,omitempty"`
	Antonyms      []string `json:"antonyms,omitempty"`
	Origin        string   `json:"origin,omitempty"`
}

// LookupWordResponse holds the result of a word lookup
type LookupWordResponse struct {
	Definitions []LookupWordDefinition `json:"definitions"`
}

// Expression represents a single expression with its contexts
type Expression struct {
	Expression string `json:"expression"`
	// Meaning is the USER'S ANSWER being graded (the learner's stated meaning),
	// NOT the notebook's stored meaning. The authoritative stored meaning the
	// answer is graded against is ReferenceMeaning.
	Meaning string `json:"meaning"`
	// ReferenceMeaning is the notebook's stored meaning for the expression — the
	// SINGLE authoritative ground truth the grader compares the user's answer
	// against. Unlike Context.ReferenceDefinition (per example sentence), it is
	// attached to the expression itself, so the stored meaning reaches the grader
	// even for a card that has no example contexts (e.g. a bare flashcard). The
	// grader must treat it as correct and authoritative and must never substitute
	// its own definition. Empty only for callers with no stored meaning.
	ReferenceMeaning  string    `json:"reference_meaning,omitempty"`
	Contexts          []Context `json:"contexts,omitempty"`
	IsExpressionInput bool      `json:"is_expression_input"`
	ResponseTimeMs    int64     `json:"response_time_ms,omitempty"` // For quality assessment
}

// Context represents a single example of an expression with its meaning from a registered notebook
type Context struct {
	Context string `json:"context"`
	Usage   string `json:"usage,omitempty"` // Optional: actual form of expression used in context (e.g., "ran" for "run")

	// Unused for now. TODO: Improve the prompt to use this.
	ReferenceDefinition string `json:"reference_definition,omitempty"` // Optional: hint/reference meaning from notebook, may be incomplete or incorrect
}

// AnswerMeaningsRequest holds parameters for answering multiple expressions
type AnswerMeaningsRequest struct {
	Expressions []Expression `json:"expressions"`
}

type AnswerMeaningsResponse struct {
	Answers []AnswerMeaning
}

// AnswerMeaning represents a single answer result
type AnswerMeaning struct {
	Expression        string              `json:"expression"`
	Meaning           string              `json:"meaning"`
	AnswersForContext []AnswersForContext `json:"answers"`
}

// AnswersForContext represents a single answer for a specific context
type AnswersForContext struct {
	Correct bool   `json:"correct"`
	Context string `json:"context"`
	Reason  string `json:"reason"`  // Explanation of why the answer is correct or incorrect
	Quality int    `json:"quality"` // 1-5 based on correctness + response time
}

const (
	DefaultMaxRetryAttempts = 3
)

// ValidateWordFormRequest holds parameters for validating a word form in reverse quiz
type ValidateWordFormRequest struct {
	Expected       string   `json:"expected"`                   // The expected word
	AcceptedForms  []string `json:"accepted_forms,omitempty"`   // Every form the card accepts (lemma, alt form, example highlights)
	UserAnswer     string   `json:"user_answer"`                // The user's answer
	Meaning        string   `json:"meaning"`                    // The meaning that was shown to the user
	Context        string   `json:"context"`                    // Optional context sentence
	ResponseTimeMs int64    `json:"response_time_ms,omitempty"` // Response time for quality assessment
}

// ValidateWordFormClassification represents the classification of a user's answer
type ValidateWordFormClassification string

const (
	// ClassificationSameWord means the answer is a different form of the expected word (e.g., "ran" for "run")
	ClassificationSameWord ValidateWordFormClassification = "same_word"
	// ClassificationSynonym means the answer is a valid synonym (e.g., "thrilled" for "excited")
	ClassificationSynonym ValidateWordFormClassification = "synonym"
	// ClassificationWrong means the answer doesn't match the meaning
	ClassificationWrong ValidateWordFormClassification = "wrong"
)

// ValidateWordFormResponse holds the result of word form validation
type ValidateWordFormResponse struct {
	// Index echoes the input item's index (0..len(params)-1) so a BATCH result
	// can be mapped back to the exact answer it grades even when the model
	// returns the array out of order. Unused by the single-item path.
	Index          int                            `json:"index"`
	Classification ValidateWordFormClassification `json:"classification"` // same_word, synonym, or wrong
	Reason         string                         `json:"reason"`         // Explanation of the classification
	Quality        int                            `json:"quality"`        // 1-5 quality assessment based on response time and expression complexity
}

// GraderInfo names what graded an answer: the provider, the model and the
// version of the grading prompts. It is recorded with every graded answer so
// graders can be compared later.
type GraderInfo struct {
	Provider      string
	Model         string
	PromptVersion string
}

// GraderDescriber is implemented by clients that can report their GraderInfo.
type GraderDescriber interface {
	GraderInfo() GraderInfo
}

// DescribeGrader returns client's GraderInfo, or the zero value when the
// client can't describe itself.
func DescribeGrader(client Client) GraderInfo {
	if d, ok := client.(GraderDescriber); ok {
		return d.GraderInfo()
	}
	return GraderInfo{}
}
