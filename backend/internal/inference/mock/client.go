// Package mock provides a deterministic inference.Client used by e2e tests.
// It avoids real OpenAI calls and instead grades answers by substring matching
// the user's input against the meaning the seed defines for each expression.
package mock

import (
	"context"
	"strings"
	"unicode"

	"github.com/at-ishikawa/langner/internal/inference"
)

type Client struct{}

func NewClient() *Client {
	return &Client{}
}

// GraderInfo names the mock grader; it uses no prompts, so it has no prompt
// version.
func (c *Client) GraderInfo() inference.GraderInfo {
	return inference.GraderInfo{Provider: "mock", Model: "mock"}
}

// isWrongAnswer returns true for sentinel answers a test scenario can use to
// force the mock grader to mark a card incorrect. Any answer starting with
// "wrong" (case-insensitive), the literal "I don't know", or empty input is
// treated as incorrect. Every other non-empty answer is marked correct so
// happy-path tests don't need to know the expected meaning in advance.
func isWrongAnswer(userAnswer string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(userAnswer))
	if trimmed == "" || trimmed == "i don't know" {
		return true
	}
	return strings.HasPrefix(trimmed, "wrong")
}

func gradeResult(userAnswer string) (correct bool, reason string) {
	if isWrongAnswer(userAnswer) {
		return false, "mock grader: answer matches the wrong-answer sentinel"
	}
	return true, "mock grader: marked correct because the answer was non-empty"
}

func (c *Client) AnswerMeanings(_ context.Context, params inference.AnswerMeaningsRequest) (inference.AnswerMeaningsResponse, error) {
	answers := make([]inference.AnswerMeaning, 0, len(params.Expressions))
	for _, expr := range params.Expressions {
		correct, reason := gradeResult(expr.Meaning)
		quality := 3
		if !correct {
			quality = 1
		}
		contexts := make([]inference.AnswersForContext, 0, len(expr.Contexts))
		for _, ctx := range expr.Contexts {
			contexts = append(contexts, inference.AnswersForContext{
				Correct: correct,
				Context: ctx.Context,
				Reason:  reason,
				Quality: quality,
			})
		}
		if len(contexts) == 0 {
			contexts = append(contexts, inference.AnswersForContext{
				Correct: correct,
				Reason:  reason,
				Quality: quality,
			})
		}
		answers = append(answers, inference.AnswerMeaning{
			Expression:        expr.Expression,
			Meaning:           expr.Meaning,
			AnswersForContext: contexts,
		})
	}
	return inference.AnswerMeaningsResponse{Answers: answers}, nil
}

// GradeCorrection deterministically grades a grammar correction: the answer is
// correct when it contains the reference correction and no longer contains the
// incorrect span (case-insensitively), or when the answer equals the correction.
// The wrong-answer sentinels still force an incorrect result.
func (c *Client) GradeCorrection(_ context.Context, params inference.GradeCorrectionRequest) (inference.GradeCorrectionResponse, error) {
	answer := strings.ToLower(strings.TrimSpace(params.UserAnswer))
	correct := strings.ToLower(strings.TrimSpace(params.Correct))
	incorrect := strings.ToLower(strings.TrimSpace(params.Incorrect))

	isCorrect := !isWrongAnswer(params.UserAnswer) &&
		strings.Contains(answer, correct) &&
		(incorrect == "" || !strings.Contains(answer, incorrect))

	reason := "mock grader: answer resolves the mistake"
	quality := 3
	if !isCorrect {
		reason = "mock grader: answer does not resolve the mistake"
		quality = 1
	}
	return inference.GradeCorrectionResponse{
		Correct: isCorrect,
		Reason:  reason,
		Quality: quality,
	}, nil
}

// sentenceMinWords is the fewest words a sentence needs for the mock grader to
// accept it.
const sentenceMinWords = 4

// sentencePlaceholders are the placeholder words of an expression ("lose
// one's temper") that a sentence fills with a real person or thing.
var sentencePlaceholders = map[string]bool{
	"someone": true, "somebody": true, "something": true, "one's": true,
	"someone's": true, "oneself": true, "sb": true, "sth": true,
}

// sentenceMetaMarkers mark a sentence that talks about the word instead of
// using it ("I learned the word ... today", "... means ...").
var sentenceMetaMarkers = []string{"the word ", "the phrase ", "the idiom ", "the expression ", " means "}

// GradeSentences deterministically grades each sentence. The usage is correct
// when the sentence has at least sentenceMinWords words, isn't a wrong-answer
// sentinel or a meta-sentence (sentenceMetaMarkers), and contains every word of
// the expression other than its placeholders, as written or with a regular
// inflection. The grammar correction capitalizes the first letter and ends the
// sentence with a period, so feedback always has a correction to show for a
// sentence written without them.
func (c *Client) GradeSentences(_ context.Context, params []inference.GradeSentenceRequest) ([]inference.GradeSentenceResponse, error) {
	results := make([]inference.GradeSentenceResponse, len(params))
	for i, p := range params {
		correct, reason := mockSentenceUsage(p.Word, p.Sentence)
		quality := 3
		if !correct {
			quality = 1
		}
		corrected := mockCorrectSentence(p.Sentence)
		note := ""
		if corrected != strings.TrimSpace(p.Sentence) {
			note = "mock grader: start the sentence with a capital letter and end it with a period."
		}
		results[i] = inference.GradeSentenceResponse{
			Index:             i,
			Correct:           correct,
			Reason:            reason,
			CorrectedSentence: corrected,
			GrammarNote:       note,
			Quality:           quality,
		}
	}
	return results, nil
}

func mockSentenceUsage(word, sentence string) (bool, string) {
	lower := " " + strings.ToLower(strings.TrimSpace(sentence)) + " "
	if isWrongAnswer(sentence) {
		return false, "mock grader: answer matches the wrong-answer sentinel"
	}
	for _, m := range sentenceMetaMarkers {
		if strings.Contains(lower, m) {
			return false, "mock grader: the sentence talks about the word instead of using it"
		}
	}
	tokens := sentenceTokens(sentence)
	if len(tokens) < sentenceMinWords {
		return false, "mock grader: the sentence is too short"
	}
	for _, w := range sentenceTokens(word) {
		if sentencePlaceholders[w] {
			continue
		}
		if !containsForm(tokens, w) {
			return false, "mock grader: the sentence doesn't use " + word
		}
	}
	return true, "mock grader: the sentence uses " + word
}

// sentenceTokens lowercases text and splits it into words (letters and
// apostrophes).
func sentenceTokens(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && r != '\''
	})
}

// containsForm reports whether tokens hold w or a regular inflection of it.
func containsForm(tokens []string, w string) bool {
	forms := []string{w, w + "s", w + "es", w + "ed", w + "d", w + "ing"}
	if stem, ok := strings.CutSuffix(w, "e"); ok {
		forms = append(forms, stem+"ing")
	}
	if stem, ok := strings.CutSuffix(w, "y"); ok {
		forms = append(forms, stem+"ies", stem+"ied")
	}
	for _, t := range tokens {
		for _, f := range forms {
			if t == f {
				return true
			}
		}
	}
	return false
}

// mockCorrectSentence capitalizes the first letter and adds a final period
// when the sentence ends without punctuation.
func mockCorrectSentence(sentence string) string {
	s := strings.TrimSpace(sentence)
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	s = string(r)
	if !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}

func (c *Client) ValidateWordForm(_ context.Context, params inference.ValidateWordFormRequest) (inference.ValidateWordFormResponse, error) {
	user := strings.ToLower(strings.TrimSpace(params.UserAnswer))
	expected := strings.ToLower(strings.TrimSpace(params.Expected))
	classification := inference.ClassificationWrong
	reason := "mock grader: user answer differs from expected"
	if user == expected {
		classification = inference.ClassificationSameWord
		reason = "mock grader: exact match"
	} else if user != "" && (strings.Contains(expected, user) || strings.Contains(user, expected)) {
		classification = inference.ClassificationSynonym
		reason = "mock grader: substring match"
	}
	return inference.ValidateWordFormResponse{
		Classification: classification,
		Reason:         reason,
		Quality:        3,
	}, nil
}

// ValidateWordFormBatch grades each item with the same per-item logic as
// ValidateWordForm, in a loop and with no network call, so tests and the e2e
// mock behave identically whether the handler batches or not.
func (c *Client) ValidateWordFormBatch(ctx context.Context, params []inference.ValidateWordFormRequest) ([]inference.ValidateWordFormResponse, error) {
	results := make([]inference.ValidateWordFormResponse, len(params))
	for i, p := range params {
		res, err := c.ValidateWordForm(ctx, p)
		if err != nil {
			return nil, err
		}
		results[i] = res
	}
	return results, nil
}

func (c *Client) LookupWord(_ context.Context, params inference.LookupWordRequest) (inference.LookupWordResponse, error) {
	return inference.LookupWordResponse{
		Definitions: []inference.LookupWordDefinition{
			{
				PartOfSpeech: "noun",
				Definition:   "(mock definition for " + params.Word + ")",
			},
		},
	}, nil
}

// Speaker is the mock-mode inference.Speaker: it returns a short silent WAV
// with no network call, so e2e and keyless dev can play a pronunciation.
type Speaker struct{}

func NewSpeaker() *Speaker {
	return &Speaker{}
}

// Speak returns 0.1 s of silence at 24 kHz, whatever the word.
func (s *Speaker) Speak(context.Context, inference.SpeechRequest) (inference.Speech, error) {
	const sampleRate = 24000
	pcm := make([]byte, sampleRate/10*2)
	return inference.Speech{
		Audio:    inference.WAVFromPCM16(pcm, sampleRate),
		MimeType: "audio/wav",
		Provider: "mock",
		Model:    "mock",
		Voice:    "silent",
	}, nil
}
