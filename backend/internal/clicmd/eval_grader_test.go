package clicmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/factory"
	"github.com/at-ishikawa/langner/internal/inference/mock"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// fakeGrader is a meaning grader whose verdict depends on its prompt version:
// "v1" accepts an answer containing "ease", "v2" accepts every answer but
// "wrong", "flaky" accepts everything on odd calls and nothing on even ones,
// and "broken" fails every request. Other graders are not used by these cases.
type fakeGrader struct {
	version string
	calls   atomic.Int64
}

func (f *fakeGrader) AnswerMeanings(_ context.Context, req inference.AnswerMeaningsRequest) (inference.AnswerMeaningsResponse, error) {
	calls := f.calls.Add(1)
	if f.version == "broken" {
		return inference.AnswerMeaningsResponse{}, errors.New("context deadline exceeded")
	}
	var out inference.AnswerMeaningsResponse
	for _, e := range req.Expressions {
		var correct bool
		switch f.version {
		case "v1":
			correct = strings.Contains(e.Meaning, "ease")
		case "v2":
			correct = e.Meaning != "wrong"
		case "flaky":
			correct = calls%2 == 1
		}
		out.Answers = append(out.Answers, inference.AnswerMeaning{Expression: e.Expression,
			AnswersForContext: []inference.AnswersForContext{{Correct: correct, Reason: f.version + " reason"}}})
	}
	return out, nil
}

func (f *fakeGrader) ValidateWordForm(context.Context, inference.ValidateWordFormRequest) (inference.ValidateWordFormResponse, error) {
	return inference.ValidateWordFormResponse{}, errors.New("not used")
}

func (f *fakeGrader) ValidateWordFormBatch(context.Context, []inference.ValidateWordFormRequest) ([]inference.ValidateWordFormResponse, error) {
	return nil, errors.New("not used")
}

func (f *fakeGrader) LookupWord(context.Context, inference.LookupWordRequest) (inference.LookupWordResponse, error) {
	return inference.LookupWordResponse{}, errors.New("not used")
}

func (f *fakeGrader) GradeCorrection(context.Context, inference.GradeCorrectionRequest) (inference.GradeCorrectionResponse, error) {
	return inference.GradeCorrectionResponse{}, errors.New("not used")
}

func (f *fakeGrader) GradeSentences(context.Context, []inference.GradeSentenceRequest) ([]inference.GradeSentenceResponse, error) {
	return nil, errors.New("not used")
}

func newFakeGrader(version string) (inference.Client, error) {
	switch version {
	case "v1", "v2", "flaky", "broken":
		return &fakeGrader{version: version}, nil
	}
	return nil, errors.New(`unknown prompt version "` + version + `"`)
}

const evalTestCases = `
- quiz_type: standard
  expression: break the ice
  meaning: to make people feel relaxed
  contexts: ["She told a joke to break the ice."]
  answer: to ease the tension
  expected: true
- quiz_type: standard
  expression: break the ice
  meaning: to make people feel relaxed
  answer: wrong
  expected: false
- quiz_type: standard
  expression: break the ice
  meaning: to make people feel relaxed
  answer: to crack frozen water
  expected: false
  note: literal sense
- quiz_type: reverse
  expression: lose one's temper
  meaning: to suddenly become angry
  answer: lost her temper
  expected: true
`

func writeCases(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cases.yml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestRunGraderEval(t *testing.T) {
	cases := writeCases(t, evalTestCases)

	t.Run("two versions: accuracy, false accepts and the case they disagree on", func(t *testing.T) {
		var out bytes.Buffer
		err := runGraderEval(context.Background(), graderEvalOptions{
			casesPath: cases, provider: "openai", model: "gpt-test", versions: []string{"v1", "v2"}, runs: 1, concurrency: 1, json: true,
		}, newFakeGrader, &out)
		require.NoError(t, err)
		var got graderReport
		require.NoError(t, json.Unmarshal(out.Bytes(), &got))
		assert.Equal(t, 4, got.Cases)
		assert.Equal(t, []versionSummary{
			{Version: "v1", Verdicts: 4, Correct: 4, Accuracy: 1},
			{Version: "v2", Verdicts: 4, Correct: 3, Accuracy: 0.75, FalseAccepts: 1},
		}, got.Versions)
		require.Len(t, got.Findings, 1)
		f := got.Findings[0]
		assert.Equal(t, 3, f.Case)
		assert.Equal(t, "to crack frozen water", f.Answer)
		assert.False(t, f.Expected)
		assert.Equal(t, "literal sense", f.Note)
		assert.Equal(t, []versionVerdict{
			{Version: "v1", Runs: []runVerdict{{Correct: false, GradedBy: "model", Reason: "v1 reason"}}},
			{Version: "v2", Runs: []runVerdict{{Correct: true, GradedBy: "model", Reason: "v2 reason"}}},
		}, f.Verdicts)
	})

	t.Run("a verdict that changes between runs is a flip", func(t *testing.T) {
		var out bytes.Buffer
		err := runGraderEval(context.Background(), graderEvalOptions{
			casesPath: cases, provider: "openai", model: "gpt-test", versions: []string{"flaky"}, runs: 2, concurrency: 1,
		}, newFakeGrader, &out)
		require.NoError(t, err)
		text := out.String()
		assert.Contains(t, text, "Grader evaluation: 4 cases from "+cases+", openai gpt-test, 2 run(s) per version")
		// 3 meaning cases flip (accepted, then rejected); the matcher settles
		// the reverse case the same way every run.
		assert.Contains(t, text, "flaky          62.5%              2              1      3")
		assert.Contains(t, text, `#1 standard "break the ice" — answer "to ease the tension" — expected correct`)
		assert.Contains(t, text, "flaky run 1: correct (model) flaky reason")
		assert.Contains(t, text, "flaky run 2: wrong   (model) flaky reason")
		assert.NotContains(t, text, "#4 reverse")
	})

	t.Run("a learner's recorded answers instead of a case file", func(t *testing.T) {
		day := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		repo := &pagedGrades{grades: []learning.AnswerGrade{
			{ID: 1, QuizType: "standard", Expression: "break the ice", ReferenceMeaning: "to make people feel relaxed",
				Answer: "to ease the tension", GradedBy: "model", FinalCorrect: true, CreatedAt: day},
			{ID: 2, QuizType: "standard", Expression: "cold feet", ReferenceMeaning: "nervousness", GradedBy: "skipped", CreatedAt: day},
			{ID: 3, QuizType: "standard", Expression: "break the ice", ReferenceMeaning: "to make people feel relaxed",
				Answer: "to crack frozen water", GradedBy: "model", CreatedAt: day},
		}}
		recorded := exportCasesOptions{userID: 9, pageSize: 2}
		var out bytes.Buffer
		err := runGraderEval(context.Background(), graderEvalOptions{
			loadRecorded: func(ctx context.Context) ([]quiz.EvalCase, error) { return recordedCases(ctx, repo, recorded) },
			source:       recordedSource("my-handle", "2026-12-01", true),
			provider:     "openai", model: "gpt-test", versions: []string{"v1", "v2"}, runs: 1, concurrency: 1,
		}, newFakeGrader, &out)
		require.NoError(t, err)
		text := out.String()
		assert.Contains(t, text, "Grader evaluation: 2 cases from the recorded answers of my-handle since 2026-12-01 (marked by the learner only), openai gpt-test")
		assert.Contains(t, text, `#2 standard "break the ice" — answer "to crack frozen water" — expected wrong`)
		assert.Len(t, repo.queries, 2, "read page by page, like the export")
	})

	t.Run("concurrent requests give the same report as one at a time", func(t *testing.T) {
		report := func(concurrency int) graderReport {
			var out bytes.Buffer
			require.NoError(t, runGraderEval(context.Background(), graderEvalOptions{
				casesPath: cases, versions: []string{"v1", "v2"}, runs: 3, concurrency: concurrency, json: true,
			}, newFakeGrader, &out))
			var got graderReport
			require.NoError(t, json.Unmarshal(out.Bytes(), &got))
			return got
		}
		assert.Equal(t, report(1), report(8))
	})

	t.Run("a failed request marks its batch as errors and the rest is still graded", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, runGraderEval(context.Background(), graderEvalOptions{
			casesPath: cases, versions: []string{"v1", "broken"}, runs: 1, concurrency: 4,
		}, newFakeGrader, &out))
		text := out.String()
		// The 3 meaning cases share one failed batch; the matcher still settles
		// the reverse case without a request.
		assert.Contains(t, text, "broken        100.0%              0              0      0       3")
		assert.Contains(t, text, "v1            100.0%              0              0      0       0")
		assert.Contains(t, text, "3 verdict(s) are missing because their grading request failed")
		assert.Contains(t, text, "broken: error   grade with prompt version broken (run 1): ")
		assert.Contains(t, text, "context deadline exceeded")
	})

	t.Run("every request failed", func(t *testing.T) {
		meaningOnly := writeCases(t, "- quiz_type: standard\n  expression: x\n  meaning: y\n  answer: z\n  expected: true\n")
		err := runGraderEval(context.Background(), graderEvalOptions{
			casesPath: meaningOnly, versions: []string{"broken"}, runs: 2, concurrency: 2,
		}, newFakeGrader, &bytes.Buffer{})
		assert.ErrorContains(t, err, "every grading request failed; the first: grade with prompt version broken")
	})

	t.Run("every case as expected", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, runGraderEval(context.Background(), graderEvalOptions{casesPath: cases, versions: []string{"v1"}, runs: 1, concurrency: 1}, newFakeGrader, &out))
		assert.Contains(t, out.String(), "Every version graded every case as expected.")
	})

	t.Run("errors", func(t *testing.T) {
		tests := []struct {
			name    string
			opts    graderEvalOptions
			wantErr string
		}{
			{name: "unknown version fails before grading", opts: graderEvalOptions{casesPath: cases, versions: []string{"v1", "v9"}, runs: 1, concurrency: 1}, wantErr: `prompt version v9: unknown prompt version "v9"`},
			{name: "no version", opts: graderEvalOptions{casesPath: cases, runs: 1, concurrency: 1}, wantErr: "--prompts names no version"},
			{name: "no concurrency", opts: graderEvalOptions{casesPath: cases, versions: []string{"v1"}, runs: 1}, wantErr: "--concurrency must be at least 1"},
			{name: "no runs", opts: graderEvalOptions{casesPath: cases, versions: []string{"v1"}}, wantErr: "--runs must be at least 1"},
			{name: "missing file", opts: graderEvalOptions{casesPath: filepath.Join(t.TempDir(), "none.yml"), versions: []string{"v1"}, runs: 1, concurrency: 1}, wantErr: "read case file"},
			{name: "empty file", opts: graderEvalOptions{casesPath: writeCases(t, "[]"), versions: []string{"v1"}, runs: 1, concurrency: 1}, wantErr: "has no cases"},
			{name: "no recorded answers to grade", opts: graderEvalOptions{
				loadRecorded: func(context.Context) ([]quiz.EvalCase, error) { return nil, nil },
				source:       "the recorded answers of my-handle", versions: []string{"v1"}, runs: 1, concurrency: 1,
			}, wantErr: "the recorded answers of my-handle include no answers to grade"},
			{name: "recorded answers can't be read", opts: graderEvalOptions{
				loadRecorded: func(context.Context) ([]quiz.EvalCase, error) { return nil, errors.New("connection refused") },
				source:       "the recorded answers of my-handle", versions: []string{"v1"}, runs: 1, concurrency: 1,
			}, wantErr: "read the recorded answers of my-handle: connection refused"},
			{name: "invalid case", opts: graderEvalOptions{casesPath: writeCases(t, "- quiz_type: standard\n  expression: x\n  meaning: y\n"), versions: []string{"v1"}, runs: 1, concurrency: 1}, wantErr: `case 1 ("x"): expected (true or false) is missing`},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				err := runGraderEval(context.Background(), tt.opts, newFakeGrader, &bytes.Buffer{})
				assert.ErrorContains(t, err, tt.wantErr)
			})
		}
	})
}

func TestEvalGraderCommand_APIKey(t *testing.T) {
	cases := writeCases(t, evalTestCases)
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "openai key missing", args: []string{"--cases", cases}, wantErr: "OPENAI_API_KEY is not set: export the openai API key to grade with openai"},
		{name: "gemini key missing", args: []string{"--cases", cases, "--provider", "gemini"}, wantErr: "GEMINI_API_KEY is not set"},
		{name: "unknown provider", args: []string{"--cases", cases, "--provider", "other"}, wantErr: "--provider must be one of openai, gemini"},
		{name: "case file and user", args: []string{"--cases", cases, "--user", "my-handle"}, wantErr: "--cases and --user cannot be used together"},
		{name: "since with a case file", args: []string{"--cases", cases, "--since", "2026-12-01"}, wantErr: "--since and --overridden-only pick recorded answers; they don't apply to --cases"},
		{name: "overridden-only with a case file", args: []string{"--cases", cases, "--overridden-only"}, wantErr: "--since and --overridden-only pick recorded answers"},
		{name: "bad since", args: []string{"--user", "my-handle", "--since", "12/01"}, wantErr: "--since must be YYYY-MM-DD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Not signed in: the model is the provider's default, with no lookup.
			withTempConfigHome(t)
			t.Setenv("LANGNER_TOKEN", "")
			t.Setenv("OPENAI_API_KEY", "")
			t.Setenv("GEMINI_API_KEY", "")
			cmd := newEvalGraderCommand()
			cmd.SetArgs(tt.args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			assert.ErrorContains(t, cmd.Execute(), tt.wantErr)
		})
	}

	t.Run("no case file and no user: the signed-in user, and an error when there is none", func(t *testing.T) {
		withTempConfigHome(t)
		t.Setenv("LANGNER_TOKEN", "")
		t.Setenv("LANGNER_SERVER", "https://nope.example")
		t.Setenv("OPENAI_API_KEY", "sk-test")
		cmd := newEvalGraderCommand()
		cmd.SetArgs([]string{"--prompts", "v1"})
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		assert.ErrorContains(t, cmd.Execute(), "no --user given, and the signed-in user can't be used: not logged in to https://nope.example")
	})

	t.Run("an unknown prompt version fails before any request", func(t *testing.T) {
		withTempConfigHome(t)
		t.Setenv("LANGNER_TOKEN", "")
		t.Setenv("OPENAI_API_KEY", "sk-test")
		cmd := newEvalGraderCommand()
		cmd.SetArgs([]string{"--cases", cases, "--prompts", "v1,v9"})
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		assert.ErrorContains(t, cmd.Execute(), `prompt version v9: unknown prompt version "v9" (known: v1, v2)`)
	})
}

func TestGraderModel(t *testing.T) {
	saved := []auth.CredentialMeta{
		{Provider: "gemini", Model: "gemini-saved", IsPrimary: true},
		{Provider: "openai", Model: "gpt-saved"},
	}
	tests := []struct {
		name        string
		saved       []auth.CredentialMeta
		learner     string
		provider    string
		providerSet bool
		model       string
		modelSet    bool
		want        [3]string
	}{
		{name: "the learner's primary provider and its model", saved: saved, learner: "my-handle", provider: "openai",
			want: [3]string{"gemini", "gemini-saved", "from my-handle's Settings"}},
		{name: "--provider picks the learner's model of that provider", saved: saved, learner: "my-handle", provider: "openai", providerSet: true,
			want: [3]string{"openai", "gpt-saved", "from my-handle's Settings"}},
		{name: "--model wins", saved: saved, learner: "my-handle", provider: "openai", model: "gpt-flag", modelSet: true,
			want: [3]string{"gemini", "gpt-flag", "from --model"}},
		{name: "a saved provider with no model falls back to the default", saved: []auth.CredentialMeta{{Provider: "openai", IsPrimary: true}},
			learner: "my-handle", provider: "openai",
			want: [3]string{"openai", factory.DefaultModel("openai"), "the provider's default: my-handle has no openai model saved in Settings"}},
		{name: "no learner: the provider's default", provider: "openai",
			want: [3]string{"openai", factory.DefaultModel("openai"), "the provider's default"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, m, from := graderModel(tt.saved, tt.learner, tt.provider, tt.providerSet, tt.model, tt.modelSet)
			assert.Equal(t, tt.want, [3]string{p, m, from})
		})
	}
}

// TestExampleCaseFiles grades every shipped case file under examples/grader-eval
// with the e2e mock grader: each file loads, every case validates, and the
// answers the deterministic rules settle (the Meaning → Word matcher) get
// their expected verdicts whatever the model would say.
func TestExampleCaseFiles(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(findRepoRoot(t), "examples", "grader-eval", "*.yml"))
	require.NoError(t, err)
	require.Len(t, files, 4)
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			var out bytes.Buffer
			err := runGraderEval(context.Background(), graderEvalOptions{casesPath: file, provider: "mock", model: "mock", versions: []string{"mock"}, runs: 1, concurrency: 1, json: true},
				func(string) (inference.Client, error) { return mock.NewClient(), nil }, &out)
			require.NoError(t, err)
			var report graderReport
			require.NoError(t, json.Unmarshal(out.Bytes(), &report))
			assert.Positive(t, report.Cases)
			for _, f := range report.Findings {
				assert.NotEqual(t, "matcher", f.Verdicts[0].Runs[0].GradedBy, "case %d (%s) is settled by the matcher against its expected verdict", f.Case, f.Expr)
			}
		})
	}
}
