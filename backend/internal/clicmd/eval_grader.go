package clicmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"
	"gopkg.in/yaml.v3"

	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/factory"
	"github.com/at-ishikawa/langner/internal/inference/openai"
	"github.com/at-ishikawa/langner/internal/learning"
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

// defaultEvalConcurrency is how many grading requests eval grader sends at
// once by default: every version, run and batch is its own request.
const defaultEvalConcurrency = 8

// defaultEvalTimeout is how long one grading request may take. It is longer
// than the quizzes' limit: a slow model grading a batch of 10 sentences can
// take over a minute, and the evaluation is about verdicts, not latency.
const defaultEvalTimeout = 3 * time.Minute

// apiKeyEnv is the environment variable holding each provider's API key.
var apiKeyEnv = map[string]string{
	inference.ProviderOpenAI: "OPENAI_API_KEY",
	inference.ProviderGemini: "GEMINI_API_KEY",
}

func newEvalGraderCommand() *cobra.Command {
	var opts graderEvalOptions
	var provider, model, prompts, user, since string
	var timeout time.Duration
	recorded := exportCasesOptions{pageSize: exportPageSize}
	cmd := &cobra.Command{
		Use:   "grader",
		Short: "Grade a case file with each prompt version and compare the verdicts",
		Long: `Grade every case of a case file (a YAML list, see examples/grader-eval) with
each prompt version, through the same grading code the quizzes use (including
the rules that settle an answer without the model, such as the Meaning → Word
matcher), and report per version: accuracy, false accepts, false rejects and
cases whose verdict flips between runs; then every case the versions disagree
on or get wrong.

The API key comes from OPENAI_API_KEY or GEMINI_API_KEY. The provider and
model are --provider and --model, or else the learner's own Settings (their
primary provider and its saved model), or else the provider's default; the
command says which it used. The exit status is 0 whenever the cases were
graded: the results are information, not a pass/fail.

Without --cases, it grades a learner's recorded answers straight from the
database (read-only), picked and labelled exactly as 'eval export' would write
them (--since and --overridden-only narrow them the same way). No file is
written. The learner is --user, or else the one 'langner login' is signed in
as. Export the answers instead to keep a fixed set to compare later or to edit
the cases.`,
		Example: `  langner-admin eval grader --cases examples/grader-eval/meaning.yml
  langner-admin eval grader --cases cases.yml --provider gemini --prompts v1,v2 --runs 3 --json
  langner-admin eval grader --since 2026-12-01 --prompts v1,v2
  langner-admin eval grader --user my-handle --overridden-only --prompts v1,v2`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case opts.casesPath != "" && user != "":
				return errors.New("--cases and --user cannot be used together: grade a case file or a learner's recorded answers")
			case opts.casesPath != "" && (since != "" || recorded.overriddenOnly):
				return errors.New("--since and --overridden-only pick recorded answers; they don't apply to --cases")
			}
			var err error
			if recorded.since, err = parseSince(since); err != nil {
				return err
			}
			providerSet, modelSet := cmd.Flags().Changed("provider"), cmd.Flags().Changed("model")
			if _, ok := apiKeyEnv[provider]; !ok {
				return fmt.Errorf("--provider must be one of %s", strings.Join(inference.AvailableProviders(), ", "))
			}
			ctx, stderr := cmd.Context(), cmd.ErrOrStderr()

			// The learner: whose answers are graded (required without --cases)
			// and whose Settings pick the model when no flag does.
			var learner string
			var db *sqlx.DB
			if opts.casesPath == "" || !providerSet || !modelSet {
				var userID int64
				learner, userID, db, err = openLearner(ctx, user, stderr)
				switch {
				case err != nil && opts.casesPath == "":
					return err
				case err != nil:
					learner = ""
					if _, err := fmt.Fprintf(stderr, "Not using a learner's model settings: %v\n", err); err != nil {
						return err
					}
				default:
					defer func() { _ = db.Close() }()
					recorded.userID = userID
				}
			}
			var saved []auth.CredentialMeta
			if db != nil && (!providerSet || !modelSet) {
				if saved, err = auth.NewCredentialsRepository(db, nil).ListCredentials(ctx, recorded.userID); err != nil {
					return fmt.Errorf("read %s's model settings: %w", learner, err)
				}
			}
			provider, model, from := graderModel(saved, learner, provider, providerSet, model, modelSet)
			if _, err := fmt.Fprintf(stderr, "Model: %s %s (%s)\n", provider, model, from); err != nil {
				return err
			}
			envName := apiKeyEnv[provider]
			apiKey := os.Getenv(envName)
			if apiKey == "" {
				return fmt.Errorf("%s is not set: export the %s API key to grade with %s", envName, provider, provider)
			}
			opts.provider, opts.model = provider, model
			if opts.casesPath == "" {
				repo := learning.NewDBAnswerGradeRepository(db)
				opts.source = recordedSource(learner, since, recorded.overriddenOnly)
				opts.loadRecorded = func(ctx context.Context) ([]quiz.EvalCase, error) {
					return recordedCases(ctx, repo, recorded)
				}
			}
			opts.versions = splitVersions(prompts)
			newClient := func(version string) (inference.Client, error) {
				opt, err := openai.WithPromptVersion(version)
				if err != nil {
					return nil, err
				}
				return factory.Build(provider, apiKey, model, opt, openai.WithTimeout(timeout))
			}
			return runGraderEval(cmd.Context(), opts, newClient, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&opts.casesPath, "cases", "", "case file to grade (YAML list of cases)")
	cmd.Flags().StringVar(&user, "user", "", "whose recorded answers to grade when there is no --cases: a username or a user id (default: the user 'langner login' is signed in as)")
	cmd.Flags().StringVar(&since, "since", "", "recorded answers only: those recorded on or after this date (YYYY-MM-DD)")
	cmd.Flags().BoolVar(&recorded.overriddenOnly, "overridden-only", false, "recorded answers only: those the learner marked correct or incorrect")
	cmd.Flags().StringVar(&provider, "provider", inference.ProviderOpenAI, "LLM provider: "+strings.Join(inference.AvailableProviders(), " or ")+" (default: the learner's primary provider in Settings, else openai)")
	cmd.Flags().StringVar(&model, "model", "", "model name (default: the learner's model for the provider in Settings, else the provider's default)")
	cmd.Flags().StringVar(&prompts, "prompts", openai.DefaultPromptVersion, "comma-separated prompt versions to compare (known: "+strings.Join(openai.PromptVersions(), ", ")+")")
	cmd.Flags().IntVar(&opts.runs, "runs", 1, "how many times each case is graded with each version")
	cmd.Flags().DurationVar(&timeout, "timeout", defaultEvalTimeout, "how long one grading request may take before it fails (the quizzes allow 1m; slow models can need more for a batch)")
	cmd.Flags().IntVar(&opts.concurrency, "concurrency", defaultEvalConcurrency, "how many grading requests (one batch of up to 10 answers each) to send at once; lower it if the provider rate-limits you")
	cmd.Flags().BoolVar(&opts.json, "json", false, "write a machine-readable JSON report")
	return cmd
}

// openLearner resolves the learner (user, or the one 'langner login' is
// signed in as) in the configured database. The caller closes db.
func openLearner(ctx context.Context, user string, stderr io.Writer) (string, int64, *sqlx.DB, error) {
	learner, err := learnerOrSignedIn(ctx, user, stderr)
	if err != nil {
		return "", 0, nil, err
	}
	_, db, err := openConfigAndDB()
	if err != nil {
		return "", 0, nil, err
	}
	userID, err := resolveUser(ctx, db, learner)
	if err != nil {
		_ = db.Close()
		return "", 0, nil, err
	}
	return learner, userID, db, nil
}

// graderModel picks the provider and model to grade with: a flag wins, else
// the learner's saved Settings (saved lists the primary provider first), else
// the provider's default. from says where the model came from.
func graderModel(saved []auth.CredentialMeta, learner, provider string, providerSet bool, model string, modelSet bool) (string, string, string) {
	if !providerSet && len(saved) > 0 {
		provider = saved[0].Provider
	}
	if modelSet {
		return provider, model, "from --model"
	}
	for _, c := range saved {
		if c.Provider == provider && c.Model != "" {
			return provider, c.Model, fmt.Sprintf("from %s's Settings", learner)
		}
	}
	if learner == "" {
		return provider, factory.DefaultModel(provider), "the provider's default"
	}
	return provider, factory.DefaultModel(provider), fmt.Sprintf("the provider's default: %s has no %s model saved in Settings", learner, provider)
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
	// loadRecorded, when set, reads the cases (a learner's recorded answers)
	// instead of casesPath; source names them in the report.
	loadRecorded func(context.Context) ([]quiz.EvalCase, error)
	source       string
	provider     string
	model        string
	versions     []string
	runs         int
	// concurrency is how many grading requests are sent at once.
	concurrency int
	json        bool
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
	if err := validateEvalCases(cases); err != nil {
		return nil, fmt.Errorf("case file %s: %w", path, err)
	}
	return cases, nil
}

// validateEvalCases checks every case, naming the first invalid one.
func validateEvalCases(cases []quiz.EvalCase) error {
	for i, c := range cases {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("case %d (%q): %w", i+1, c.Expression, err)
		}
	}
	return nil
}

// recordedSource names a learner's recorded answers in the report.
func recordedSource(user, since string, overriddenOnly bool) string {
	s := fmt.Sprintf("the recorded answers of %s", user)
	if since != "" {
		s += " since " + since
	}
	if overriddenOnly {
		s += " (marked by the learner only)"
	}
	return s
}

// loadCases returns the cases to grade and what they are, for the report.
func (o graderEvalOptions) loadCases(ctx context.Context) ([]quiz.EvalCase, string, error) {
	if o.loadRecorded == nil {
		cases, err := loadEvalCases(o.casesPath)
		return cases, o.casesPath, err
	}
	cases, err := o.loadRecorded(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", o.source, err)
	}
	if len(cases) == 0 {
		return nil, "", fmt.Errorf("%s include no answers to grade", o.source)
	}
	if err := validateEvalCases(cases); err != nil {
		return nil, "", fmt.Errorf("%s: %w", o.source, err)
	}
	return cases, o.source, nil
}

// runGraderEval grades the cases with every version (newClient builds the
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
	if opts.concurrency < 1 {
		return fmt.Errorf("--concurrency must be at least 1, got %d", opts.concurrency)
	}
	cases, source, err := opts.loadCases(ctx)
	if err != nil {
		return err
	}
	clients := make([]inference.Client, len(opts.versions))
	for i, v := range opts.versions {
		if clients[i], err = newClient(v); err != nil {
			return fmt.Errorf("prompt version %s: %w", v, err)
		}
	}

	report := graderReport{Provider: opts.provider, Model: opts.model, Source: source, Runs: opts.runs, Cases: len(cases)}
	verdicts, err := gradeAllRuns(ctx, opts, clients, cases)
	if err != nil {
		return err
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

// evalVerdict is one case's result in one run: its grade, or — when the
// request grading its batch failed — the error.
type evalVerdict struct {
	quiz.GradeResult
	Err string
}

// gradeAllRuns grades every batch of the cases with every version, opts.runs
// times, sending up to opts.concurrency requests at once, and returns
// verdicts[version][run][case]. A failed request marks its batch's cases with
// the error and the rest carry on, so one slow batch doesn't throw away the
// others; only when every request failed is it an error.
func gradeAllRuns(ctx context.Context, opts graderEvalOptions, clients []inference.Client, cases []quiz.EvalCase) ([][][]evalVerdict, error) {
	batches, err := quiz.EvalBatches(cases)
	if err != nil {
		return nil, err
	}
	verdicts := make([][][]evalVerdict, len(opts.versions))
	for vi := range verdicts {
		verdicts[vi] = make([][]evalVerdict, opts.runs)
		for run := range verdicts[vi] {
			verdicts[vi][run] = make([]evalVerdict, len(cases))
		}
	}
	var group errgroup.Group
	group.SetLimit(opts.concurrency)
	var mu sync.Mutex
	var failed int
	var firstErr error
	for vi, v := range opts.versions {
		for run := range opts.runs {
			for _, batch := range batches {
				group.Go(func() error {
					// Each job writes only its own cases of its own run.
					graded, err := quiz.GradeEvalBatch(ctx, clients[vi], cases, batch)
					if err != nil {
						err = fmt.Errorf("grade with prompt version %s (run %d): %w", v, run+1, err)
						mu.Lock()
						failed++
						if firstErr == nil {
							firstErr = err
						}
						mu.Unlock()
						for _, i := range batch {
							verdicts[vi][run][i] = evalVerdict{Err: err.Error()}
						}
						return nil
					}
					for k, i := range batch {
						verdicts[vi][run][i] = evalVerdict{GradeResult: graded[k]}
					}
					return nil
				})
			}
		}
	}
	_ = group.Wait()
	if failed == len(opts.versions)*opts.runs*len(batches) {
		return nil, fmt.Errorf("every grading request failed; the first: %w", firstErr)
	}
	return verdicts, nil
}

// graderReport is the result of an evaluation (the --json output).
type graderReport struct {
	Provider string           `json:"provider"`
	Model    string           `json:"model"`
	Source   string           `json:"source"`
	Cases    int              `json:"cases"`
	Runs     int              `json:"runs"`
	Versions []versionSummary `json:"versions"`
	Findings []caseFinding    `json:"findings"`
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
	// Errors counts the verdicts missing because their batch's request
	// failed; they are left out of the counts above.
	Errors int `json:"errors"`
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
	// Error is why this run's verdict is missing: its batch's request failed.
	Error string `json:"error,omitempty"`
}

func summarizeVersions(versions []string, cases []quiz.EvalCase, verdicts [][][]evalVerdict) []versionSummary {
	out := make([]versionSummary, len(versions))
	for vi, v := range versions {
		s := versionSummary{Version: v}
		for ci, c := range cases {
			want := *c.Expected
			var first *bool
			flipped := false
			for _, run := range verdicts[vi] {
				if run[ci].Err != "" {
					s.Errors++
					continue
				}
				got := run[ci].Correct
				if first == nil {
					first = &got
				}
				s.Verdicts++
				switch {
				case got == want:
					s.Correct++
				case got:
					s.FalseAccepts++
				default:
					s.FalseRejects++
				}
				flipped = flipped || got != *first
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

func findings(versions []string, cases []quiz.EvalCase, verdicts [][][]evalVerdict) []caseFinding {
	var out []caseFinding
	for ci, c := range cases {
		want := *c.Expected
		var first *bool
		listed := false
		f := caseFinding{Case: ci + 1, QuizType: c.QuizType, Expr: c.Expression, Answer: c.Answer, Expected: want, Note: c.Note}
		for vi, v := range versions {
			vv := versionVerdict{Version: v}
			for _, run := range verdicts[vi] {
				r := run[ci]
				if r.Err != "" {
					listed = true
					vv.Runs = append(vv.Runs, runVerdict{Error: r.Err})
					continue
				}
				if first == nil {
					first = &r.Correct
				}
				listed = listed || r.Correct != want || r.Correct != *first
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
	fmt.Fprintf(&b, "Grader evaluation: %d cases from %s, %s %s, %d run(s) per version\n\n", r.Cases, r.Source, r.Provider, r.Model, r.Runs)
	b.WriteString("Accuracy, false accepts and false rejects count every verdict of every run; flips count the cases whose verdict changed between runs.\n\n")
	fmt.Fprintf(&b, "%-10s %9s %14s %14s %6s %7s\n", "version", "accuracy", "false accepts", "false rejects", "flips", "errors")
	missing := 0
	for _, v := range r.Versions {
		fmt.Fprintf(&b, "%-10s %8.1f%% %14d %14d %6d %7d\n", v.Version, 100*v.Accuracy, v.FalseAccepts, v.FalseRejects, v.Flips, v.Errors)
		missing += v.Errors
	}
	if missing > 0 {
		fmt.Fprintf(&b, "\n%d verdict(s) are missing because their grading request failed (each is listed below as \"error\"); they are left out of the other counts. Re-run, raise --timeout or lower --concurrency.\n", missing)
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
				if run.Error != "" {
					fmt.Fprintf(&b, "    %-*s %-7s %s\n", labelWidth, runLabel(vv.Version, i, r.Runs), "error", run.Error)
					continue
				}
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
