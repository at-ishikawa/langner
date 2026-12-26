package quiz

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
)

// Grader evaluation (`langner-admin eval grader`): labelled answers ("cases")
// are graded through the same grading code the quizzes use, so a case's
// verdict is the verdict a learner would have seen — including the
// deterministic rules (empty answer, the reverse matcher) that settle an answer
// without asking the model.

// EvalCase is one labelled answer of a grader test set. A case file is a YAML
// list of them; `langner-admin eval export` writes the same format from the
// recorded answers.
type EvalCase struct {
	// QuizType is standard (Word → Meaning), reverse (Meaning → Word),
	// sentence (Word → Sentence) or root_family (a Roots meaning).
	QuizType string `yaml:"quiz_type" json:"quiz_type"`
	// Expression is the word asked about (reverse: the expected word;
	// root_family: the origin).
	Expression string `yaml:"expression" json:"expression"`
	// Language is a root_family origin's language (e.g. Latin).
	Language string `yaml:"language,omitempty" json:"language,omitempty"`
	// Meaning is the stored meaning the answer is graded against (reverse:
	// the meaning shown).
	Meaning string `yaml:"meaning" json:"meaning"`
	// AcceptedForms are other forms a reverse card accepts (inflected forms
	// used in its examples); the expression is always accepted.
	AcceptedForms []string `yaml:"accepted_forms,omitempty" json:"accepted_forms,omitempty"`
	// AcceptSynonym marks a reverse answer given on the retry after a
	// synonym, where the app accepts a synonym as correct.
	AcceptSynonym bool `yaml:"accept_synonym,omitempty" json:"accept_synonym,omitempty"`
	// Contexts are example sentences of the word (reverse: the first is the
	// context sentence sent to the grader).
	Contexts []string `yaml:"contexts,omitempty" json:"contexts,omitempty"`
	// Answer is the learner's answer (sentence: the sentence they wrote).
	Answer string `yaml:"answer" json:"answer"`
	// Expected is the verdict the grader should give.
	Expected *bool  `yaml:"expected" json:"expected"`
	Note     string `yaml:"note,omitempty" json:"note,omitempty"`
}

// Validate reports what a case is missing to be graded.
func (c EvalCase) Validate() error {
	switch c.QuizType {
	case learning.AnswerQuizStandard, learning.AnswerQuizReverse, learning.AnswerQuizSentence, learning.AnswerQuizRootFamily:
	default:
		return fmt.Errorf("quiz_type %q is not one of %s, %s, %s, %s", c.QuizType,
			learning.AnswerQuizStandard, learning.AnswerQuizReverse, learning.AnswerQuizSentence, learning.AnswerQuizRootFamily)
	}
	if strings.TrimSpace(c.Expression) == "" {
		return errors.New("expression is empty")
	}
	if strings.TrimSpace(c.Meaning) == "" {
		return errors.New("meaning is empty")
	}
	if c.Expected == nil {
		return errors.New("expected (true or false) is missing")
	}
	if c.AcceptSynonym && c.QuizType != learning.AnswerQuizReverse {
		return errors.New("accept_synonym applies to reverse cases only")
	}
	return nil
}

// evalBatchSize is how many answers of a quiz type are graded in one request,
// the size of a quiz's feedback batch.
const evalBatchSize = 10

// GradeEvalCases grades every case with client and returns one result per
// case, in order. Each quiz type is graded in batches with the quizzes' own
// batch graders, falling back to grading one answer at a time when a batched
// response can't be read — exactly what a quiz submit does.
func GradeEvalCases(ctx context.Context, client inference.Client, cases []EvalCase) ([]GradeResult, error) {
	s := &Service{clientResolver: inference.StaticResolver(client)}
	results := make([]GradeResult, len(cases))
	byType := make(map[string][]int)
	for i, c := range cases {
		if err := c.Validate(); err != nil {
			return nil, fmt.Errorf("case %d (%q): %w", i+1, c.Expression, err)
		}
		byType[c.QuizType] = append(byType[c.QuizType], i)
	}
	for quizType, indices := range byType {
		for start := 0; start < len(indices); start += evalBatchSize {
			chunk := indices[start:min(start+evalBatchSize, len(indices))]
			graded, err := s.gradeEvalChunk(ctx, quizType, cases, chunk)
			if err != nil {
				return nil, err
			}
			for k, i := range chunk {
				results[i] = graded[k]
			}
		}
	}
	return results, nil
}

// gradeEvalChunk grades the cases at indices, all of quizType.
func (s *Service) gradeEvalChunk(ctx context.Context, quizType string, cases []EvalCase, indices []int) ([]GradeResult, error) {
	answers := make([]string, len(indices))
	noTimes := make([]int64, len(indices))
	for k, i := range indices {
		answers[k] = cases[i].Answer
	}
	switch quizType {
	case learning.AnswerQuizStandard, learning.AnswerQuizSentence:
		cards := make([]Card, len(indices))
		for k, i := range indices {
			cards[k] = evalCard(cases[i])
		}
		batch, single := s.GradeNotebookAnswerBatch, s.GradeNotebookAnswer
		if quizType == learning.AnswerQuizSentence {
			batch, single = s.GradeSentenceAnswerBatch, s.GradeSentenceAnswer
		}
		return gradeWithFallback(len(indices),
			func() ([]GradeResult, error) { return batch(ctx, 0, cards, answers, noTimes) },
			func(k int) (GradeResult, error) { return single(ctx, 0, cards[k], answers[k], 0) })
	case learning.AnswerQuizReverse:
		cards := make([]ReverseCard, len(indices))
		for k, i := range indices {
			cards[k] = evalReverseCard(cases[i])
		}
		results, err := gradeWithFallback(len(indices),
			func() ([]GradeResult, error) { return s.GradeReverseAnswerBatch(ctx, 0, cards, answers, noTimes) },
			func(k int) (GradeResult, error) { return s.GradeReverseAnswer(ctx, 0, cards[k], answers[k], 0) })
		if err != nil {
			return nil, err
		}
		for k, i := range indices {
			if cases[i].AcceptSynonym {
				results[k] = AcceptSynonymOnRetry(results[k])
			}
		}
		return results, nil
	}
	families := make([]RootFamily, len(indices))
	matched := make([]int, len(indices))
	groups := make([]RootFamilyGroup, len(indices))
	for k, i := range indices {
		families[k] = RootFamily{Origin: cases[i].Expression, Language: cases[i].Language, Meaning: cases[i].Meaning}
		matched[k] = k
		groups[k] = RootFamilyGroup{Meaning: cases[i].Answer}
	}
	return s.gradeRootFamilyMeanings(ctx, 0, families, matched, groups)
}

// gradeWithFallback grades n answers with batch or — when the batched
// response couldn't be read (inference.ErrMalformedResponse) — one by one with
// single, like a quiz submit (server.gradeBatch).
func gradeWithFallback(n int, batch func() ([]GradeResult, error), single func(k int) (GradeResult, error)) ([]GradeResult, error) {
	results, err := batch()
	if err == nil {
		return results, nil
	}
	if !errors.Is(err, inference.ErrMalformedResponse) {
		return nil, err
	}
	out := make([]GradeResult, n)
	for k := range out {
		r, err := single(k)
		if err != nil {
			return nil, err
		}
		out[k] = r
	}
	return out, nil
}

// evalCard is the Word → Meaning / Word → Sentence card of c, with its examples
// as the grader's contexts the way the card loaders build them.
func evalCard(c EvalCase) Card {
	card := Card{Entry: c.Expression, Meaning: c.Meaning}
	for _, text := range c.Contexts {
		card.Contexts = append(card.Contexts, inference.Context{Context: text, ReferenceDefinition: c.Meaning})
	}
	return card
}

// evalReverseCard is the Meaning → Word card of c: the expected word and the
// case's accepted forms are its answers, the first context its sentence.
func evalReverseCard(c EvalCase) ReverseCard {
	card := ReverseCard{Expression: c.Expression, Meaning: c.Meaning}
	for _, text := range c.Contexts {
		card.Contexts = append(card.Contexts, ReverseContext{Context: text})
	}
	card.AcceptedForms = uniqueForms(append([]string{c.Expression}, c.AcceptedForms...))
	return card
}
