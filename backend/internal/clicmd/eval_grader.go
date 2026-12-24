package clicmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/factory"
	"github.com/at-ishikawa/langner/internal/inference/openai"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// NewEvalCommand groups the grader evaluation tools: grading a labelled case
// file with one or more prompt versions, and exporting a learner's recorded
// answers as such a case file.
func NewEvalCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Evaluate the answer graders with labelled cases",
	}
	cmd.AddCommand(newEvalGraderCommand(), newEvalExportCommand())
	return cmd
}

// apiKeyEnv is the environment variable holding each provider's API key.
var apiKeyEnv = map[string]string{
	inference.ProviderOpenAI: "OPENAI_API_KEY",
	inference.ProviderGemini: "GEMINI_API_KEY",
}

func newEvalGraderCommand() *cobra.Command {
	var opts graderEvalOptions
	var provider, model, prompts string
	cmd := &cobra.Command{
		Use:   "grader",
		Short: "Grade a case file with each prompt version and compare the verdicts",
		Long: `Grade every case of a case file (a YAML list, see examples/grader-eval) with
each prompt version, through the same grading code the quizzes use (including
the rules that settle an answer without the model, such as the Meaning → Word
matcher), and report per version: accuracy, false accepts, false rejects and
cases whose verdict flips between runs; then every case the versions disagree
on or get wrong.

The API key comes from OPENAI_API_KEY or GEMINI_API_KEY. The exit status is 0
whenever the cases were graded: the results are information, not a pass/fail.`,
		Example: `  langner-admin eval grader --cases examples/grader-eval/meaning.yml
  langner-admin eval grader --cases cases.yml --provider gemini --prompts v1,v2 --runs 3 --json`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if opts.casesPath == "" {
				return errors.New("--cases is required")
			}
			envName, ok := apiKeyEnv[provider]
			if !ok {
				return fmt.Errorf("--provider must be one of %s", strings.Join(inference.AvailableProviders(), ", "))
			}
			apiKey := os.Getenv(envName)
			if apiKey == "" {
				return fmt.Errorf("%s is not set: export the %s API key to grade with %s", envName, provider, provider)
			}
			if model == "" {
				model = factory.DefaultModel(provider)
			}
			opts.provider, opts.model = provider, model
			opts.versions = splitVersions(prompts)
			newClient := func(version string) (inference.Client, error) {
				opt, err := openai.WithPromptVersion(version)
				if err != nil {
					return nil, err
				}
				return factory.Build(provider, apiKey, model, opt)
			}
			return runGraderEval(cmd.Context(), opts, newClient, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&opts.casesPath, "cases", "", "case file to grade (YAML list of cases)")
	cmd.Flags().StringVar(&provider, "provider", inference.ProviderOpenAI, "LLM provider: "+strings.Join(inference.AvailableProviders(), " or "))
	cmd.Flags().StringVar(&model, "model", "", "model name (default: the provider's default model)")
	cmd.Flags().StringVar(&prompts, "prompts", openai.DefaultPromptVersion, "comma-separated prompt versions to compare (known: "+strings.Join(openai.PromptVersions(), ", ")+")")
	cmd.Flags().IntVar(&opts.runs, "runs", 1, "how many times each case is graded with each version")
	cmd.Flags().BoolVar(&opts.json, "json", false, "write a machine-readable JSON report")
	return cmd
}

func splitVersions(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

type graderEvalOptions struct {
	casesPath string
	provider  string
	model     string
	versions  []string
	runs      int
	json      bool
}

// loadEvalCases reads and validates a case file.
func loadEvalCases(path string) ([]quiz.EvalCase, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read case file: %w", err)
	}
	var cases []quiz.EvalCase
	if err := yaml.Unmarshal(data, &cases); err != nil {
		return nil, fmt.Errorf("parse case file %s: %w", path, err)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("case file %s has no cases", path)
	}
	for i, c := range cases {
		if err := c.Validate(); err != nil {
			return nil, fmt.Errorf("case file %s: case %d (%q): %w", path, i+1, c.Expression, err)
		}
	}
	return cases, nil
}

// runGraderEval grades the case file with every version (newClient builds the
// grader of a version) opts.runs times and writes the report to out. Every
// version's client is built before anything is graded, so an unknown version
// fails at once.
func runGraderEval(ctx context.Context, opts graderEvalOptions, newClient func(version string) (inference.Client, error), out io.Writer) error {
	if len(opts.versions) == 0 {
		return errors.New("--prompts names no version")
	}
	if opts.runs < 1 {
		return fmt.Errorf("--runs must be at least 1, got %d", opts.runs)
	}
	cases, err := loadEvalCases(opts.casesPath)
	if err != nil {
		return err
	}
	clients := make([]inference.Client, len(opts.versions))
	for i, v := range opts.versions {
		if clients[i], err = newClient(v); err != nil {
			return fmt.Errorf("prompt version %s: %w", v, err)
		}
	}

	report := graderReport{Provider: opts.provider, Model: opts.model, CasesFile: opts.casesPath, Runs: opts.runs, Cases: len(cases)}
	// verdicts[v][run][case]
	verdicts := make([][][]quiz.GradeResult, len(opts.versions))
	for vi, v := range opts.versions {
		for run := range opts.runs {
			results, err := quiz.GradeEvalCases(ctx, clients[vi], cases)
			if err != nil {
				return fmt.Errorf("grade with prompt version %s (run %d): %w", v, run+1, err)
			}
			verdicts[vi] = append(verdicts[vi], results)
		}
	}
	report.Versions = summarizeVersions(opts.versions, cases, verdicts)
	report.Findings = findings(opts.versions, cases, verdicts)
	if opts.json {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	return writeGraderReport(out, report)
}

// graderReport is the result of an evaluation (the --json output).
type graderReport struct {
	Provider  string           `json:"provider"`
	Model     string           `json:"model"`
	CasesFile string           `json:"cases_file"`
	Cases     int              `json:"cases"`
	Runs      int              `json:"runs"`
	Versions  []versionSummary `json:"versions"`
	Findings  []caseFinding    `json:"findings"`
}

// versionSummary counts the verdicts of one prompt version over every run.
type versionSummary struct {
	Version  string  `json:"version"`
	Verdicts int     `json:"verdicts"`
	Correct  int     `json:"correct"`
	Accuracy float64 `json:"accuracy"`
	// FalseAccepts are verdicts "correct" on an answer expected wrong;
	// FalseRejects are verdicts "wrong" on an answer expected correct.
	FalseAccepts int `json:"false_accepts"`
	FalseRejects int `json:"false_rejects"`
	// Flips counts the cases whose verdict differed between runs.
	Flips int `json:"flips"`
}

// caseFinding is a case the versions disagree on, or one a version got wrong
// in a run.
type caseFinding struct {
	Case     int              `json:"case"` // 1-based position in the case file
	QuizType string           `json:"quiz_type"`
	Expr     string           `json:"expression"`
	Answer   string           `json:"answer"`
	Expected bool             `json:"expected"`
	Note     string           `json:"note,omitempty"`
	Verdicts []versionVerdict `json:"verdicts"`
}

// versionVerdict is one version's verdicts on a case, one per run.
type versionVerdict struct {
	Version string       `json:"version"`
	Runs    []runVerdict `json:"runs"`
}

type runVerdict struct {
	Correct        bool   `json:"correct"`
	GradedBy       string `json:"graded_by"`
	Classification string `json:"classification,omitempty"`
	Reason         string `json:"reason"`
}

func summarizeVersions(versions []string, cases []quiz.EvalCase, verdicts [][][]quiz.GradeResult) []versionSummary {
	out := make([]versionSummary, len(versions))
	for vi, v := range versions {
		s := versionSummary{Version: v}
		for ci, c := range cases {
			want := *c.Expected
			first := verdicts[vi][0][ci].Correct
			flipped := false
			for _, run := range verdicts[vi] {
				got := run[ci].Correct
				s.Verdicts++
				switch {
				case got == want:
					s.Correct++
				case got:
					s.FalseAccepts++
				default:
					s.FalseRejects++
				}
				flipped = flipped || got != first
			}
			if flipped {
				s.Flips++
			}
		}
		if s.Verdicts > 0 {
			s.Accuracy = float64(s.Correct) / float64(s.Verdicts)
		}
		out[vi] = s
	}
	return out
}

func findings(versions []string, cases []quiz.EvalCase, verdicts [][][]quiz.GradeResult) []caseFinding {
	var out []caseFinding
	for ci, c := range cases {
		want := *c.Expected
		first := verdicts[0][0][ci].Correct
		listed := false
		f := caseFinding{Case: ci + 1, QuizType: c.QuizType, Expr: c.Expression, Answer: c.Answer, Expected: want, Note: c.Note}
		for vi, v := range versions {
			vv := versionVerdict{Version: v}
			for _, run := range verdicts[vi] {
				r := run[ci]
				listed = listed || r.Correct != want || r.Correct != first
				vv.Runs = append(vv.Runs, runVerdict{Correct: r.Correct, GradedBy: r.Grading.By, Classification: r.Grading.Classification, Reason: r.Grading.Reason})
			}
			f.Verdicts = append(f.Verdicts, vv)
		}
		if listed {
			out = append(out, f)
		}
	}
	return out
}

func verdictWord(correct bool) string {
	if correct {
		return "correct"
	}
	return "wrong"
}

// runLabel names a version's run in the report: the version alone when there
// is one run per version.
func runLabel(version string, run, runs int) string {
	if runs > 1 {
		return fmt.Sprintf("%s run %d:", version, run+1)
	}
	return version + ":"
}

// writeGraderReport writes the human-readable report.
func writeGraderReport(out io.Writer, r graderReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Grader evaluation: %d cases from %s, %s %s, %d run(s) per version\n\n", r.Cases, r.CasesFile, r.Provider, r.Model, r.Runs)
	b.WriteString("Accuracy, false accepts and false rejects count every verdict of every run; flips count the cases whose verdict changed between runs.\n\n")
	fmt.Fprintf(&b, "%-10s %9s %14s %14s %6s\n", "version", "accuracy", "false accepts", "false rejects", "flips")
	for _, v := range r.Versions {
		fmt.Fprintf(&b, "%-10s %8.1f%% %14d %14d %6d\n", v.Version, 100*v.Accuracy, v.FalseAccepts, v.FalseRejects, v.Flips)
	}
	if len(r.Findings) == 0 {
		b.WriteString("\nEvery version graded every case as expected.\n")
		_, err := io.WriteString(out, b.String())
		return err
	}
	b.WriteString("\nCases the versions disagree on or get wrong:\n")
	labelWidth := 0
	for _, v := range r.Versions {
		labelWidth = max(labelWidth, len(runLabel(v.Version, 0, r.Runs)))
	}
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "\n#%d %s %q — answer %q — expected %s\n", f.Case, f.QuizType, f.Expr, f.Answer, verdictWord(f.Expected))
		if f.Note != "" {
			fmt.Fprintf(&b, "    note: %s\n", f.Note)
		}
		for _, vv := range f.Verdicts {
			for i, run := range vv.Runs {
				by := run.GradedBy
				if run.Classification != "" {
					by += ", " + run.Classification
				}
				fmt.Fprintf(&b, "    %-*s %-7s (%s) %s\n", labelWidth, runLabel(vv.Version, i, r.Runs), verdictWord(run.Correct), by, run.Reason)
			}
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}
