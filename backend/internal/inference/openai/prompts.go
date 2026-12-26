package openai

import (
	"fmt"
	"sort"
	"strings"
)

// Prompt versions of the graders. Each version is a complete set of grading
// prompts — the meaning grader (AnswerMeanings), the reverse grader
// (ValidateWordForm / ValidateWordFormBatch) and the Word → Sentence grader
// (GradeSentences) — so two versions can be compared on the same model with
// `langner-admin eval grader`. The server grades with DefaultPromptVersion and
// records it with each graded answer.
const (
	PromptVersionV1 = "v1"
	// PromptVersionV2 tightens the reverse grader (see prompts_v2.go).
	PromptVersionV2 = "v2"
	// DefaultPromptVersion is the version a client uses unless
	// WithPromptVersion selects another.
	DefaultPromptVersion = PromptVersionV1
)

// gradingPrompts are the prompts of one version. A new version adds its own
// texts (e.g. prompts_v2.go) and one entry in promptVersions; prompts it does
// not change can reuse the previous version's constants.
type gradingPrompts struct {
	meaningSystem      string
	meaningExamples    []meaningPromptExample
	reverseSystem      string
	reverseBatchSystem string
	sentenceSystem     string
}

var promptVersions = map[string]gradingPrompts{
	PromptVersionV1: {
		meaningSystem:      meaningSystemPromptV1,
		meaningExamples:    meaningExamplesV1,
		reverseSystem:      validateWordFormSystemPromptV1,
		reverseBatchSystem: validateWordFormBatchSystemPromptV1,
		sentenceSystem:     gradeSentencesSystemPromptV1,
	},
	PromptVersionV2: {
		meaningSystem:      meaningSystemPromptV1,
		meaningExamples:    meaningExamplesV1,
		reverseSystem:      validateWordFormSystemPromptV2,
		reverseBatchSystem: validateWordFormBatchSystemPromptV2,
		sentenceSystem:     gradeSentencesSystemPromptV1,
	},
}

// PromptVersions returns the known prompt versions, sorted.
func PromptVersions() []string {
	out := make([]string, 0, len(promptVersions))
	for v := range promptVersions {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// WithPromptVersion selects the grading prompts of version. An unknown version
// is an error, so a typo never silently grades with another version.
func WithPromptVersion(version string) (Option, error) {
	if _, ok := promptVersions[version]; !ok {
		return nil, fmt.Errorf("unknown prompt version %q (known: %s)", version, strings.Join(PromptVersions(), ", "))
	}
	return func(o *options) { o.promptVersion = version }, nil
}

// WithProvider names the provider the client talks to (default "openai"), as
// GraderInfo reports it. The gemini package sets it for its OpenAI-compatible
// client.
func WithProvider(provider string) Option {
	return func(o *options) {
		if provider != "" {
			o.provider = provider
		}
	}
}
