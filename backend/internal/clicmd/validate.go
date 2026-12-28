package clicmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/datasync"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
)

func NewValidateCommand() *cobra.Command {
	var fix bool

	command := &cobra.Command{
		Use:   "validate [file|dir]",
		Short: "Validate notebooks for consistency and correctness",
		Long: "Validate notebooks. With no argument, validates every notebook the " +
			"config file names (and checks DB consistency when a database is " +
			"configured). With a file/dir argument, validates just that " +
			"notebook bundle — any folder `langner notebooks push` takes: an " +
			"index.yml + the files it references, or a composite folder of " +
			"family subfolders (definitions/, etymology/, …) sharing one id — " +
			"through the same parser the server uses, no config or database " +
			"required. For a composite folder it also checks that the families " +
			"declare the same id and that every origin_parts reference in " +
			"definitions/ resolves to an origin in etymology/.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// File-mode: validate a single bundle without a full config.
			if len(args) == 1 {
				return validateBundlePath(cmd.OutOrStdout(), args[0], fix)
			}

			cfg, err := loadConfig()
			if err != nil {
				return err
			}

			// Create validator with configured interval calculator
			calculator := notebook.NewIntervalCalculator(cfg.Quiz.Algorithm, cfg.Quiz.FixedIntervals)
			validator := notebook.NewValidator(
				cfg.Notebooks.LearningNotesDirectory,
				cfg.Notebooks.StoriesDirectories,
				cfg.Notebooks.FlashcardsDirectories,
				cfg.Notebooks.DefinitionsDirectories,
				cfg.Notebooks.EtymologyDirectories,
				cfg.Dictionaries.RapidAPI.CacheDirectory,
				calculator,
			)

			var result *notebook.ValidationResult

			if fix {
				// Run auto-fix
				fmt.Println("Running auto-fix...")
				fixResult, err := validator.Fix()
				if err != nil {
					return fmt.Errorf("validator.Fix() > %w", err)
				}

				// Display what was fixed
				fixCount := len(fixResult.Warnings)
				if fixCount > 0 {
					fmt.Printf("Auto-fix completed. %d change(s) made.\n", fixCount)
				} else {
					fmt.Println("Auto-fix completed. No changes needed.")
				}
				fmt.Println()

				// Re-validate to check for remaining issues
				fmt.Println("Re-validating files...")
				result, err = validator.Validate()
				if err != nil {
					return fmt.Errorf("validator.Validate() > %w", err)
				}
			} else {
				// Run validation only
				result, err = validator.Validate()
				if err != nil {
					return fmt.Errorf("validator.Validate() > %w", err)
				}
			}

			if err := addSourceIssues(cfg, result); err != nil {
				return err
			}

			// Display results
			displayValidationResults(result)

			// DB consistency validation (auto-detect)
			dbResult, err := validateDBConsistency(cmd.Context(), cfg)
			if err != nil {
				fmt.Printf("Warning: DB consistency check failed: %v\n\n", err)
			}

			// Exit with error code if there are validation errors
			if result.HasErrors() {
				return fmt.Errorf("validation failed with %d error(s)",
					len(result.LearningNotesErrors)+len(result.ConsistencyErrors))
			}
			if dbResult != nil && dbResult.HasMismatches() {
				return fmt.Errorf("DB consistency validation failed with %d mismatch(es)", len(dbResult.Mismatches))
			}

			return nil
		},
	}

	command.Flags().BoolVar(&fix, "fix", false, "Automatically fix validation errors")

	return command
}

// validateBundlePath validates one notebook bundle the way `langner notebooks
// push` resolves it (resolveNotebookBundle), so any folder push takes is
// checked through the same code. A composite folder is reported per family,
// plus the checks that span families.
func validateBundlePath(w io.Writer, path string, fix bool) error {
	files, meta, err := resolveNotebookBundle(path)
	if err != nil {
		return err
	}
	if meta.Kind != compositeBundleKind {
		if err := validateBundleLocally(files, meta); err != nil {
			return fmt.Errorf("validation failed: %w", err)
		}
		_, _ = fmt.Fprintf(w, "✓ %s notebook %q parses cleanly (%d file(s))\n", meta.Kind, meta.ID, len(files))
		printSourceWarnings(w, files, meta)
		return nil
	}
	if fix {
		return fmt.Errorf("--fix does not rewrite a composite notebook folder; fix its files by hand, then run validate again")
	}

	// resolveNotebookBundle has already parsed every family through its
	// reader and checked that the families share one id.
	var families []string
	fileCount := make(map[string]int)
	for _, f := range files {
		if fileCount[f.Family] == 0 {
			families = append(families, f.Family)
		}
		fileCount[f.Family]++
	}
	width := 0
	for _, family := range families {
		width = max(width, len(family)+1)
	}
	_, _ = fmt.Fprintf(w, "✓ %s (composite: %s)\n", meta.ID, strings.Join(families, ", "))
	for _, family := range families {
		_, _ = fmt.Fprintf(w, "  ✓ %-*s %d file(s) parse cleanly\n", width, family+":", fileCount[family])
	}
	_, _ = fmt.Fprintf(w, "  ✓ ids match (%s)\n", meta.ID)
	// Each family's source references resolve against its own sources.
	if _, err := notebook.ParseBundle(meta.ID, bundleNotebookFiles(files, meta)); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	if fileCount[notebook.FamilyDefinitions] == 0 || fileCount[notebook.FamilyEtymology] == 0 {
		return nil
	}
	refs, unresolved, err := checkCompositeOrigins(files, meta.ID)
	if err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}
	if len(unresolved) > 0 {
		_, _ = fmt.Fprintf(w, "  ✗ origin_parts: %d of %d reference(s) don't resolve to an origin in etymology/\n", len(unresolved), refs)
		for _, u := range unresolved {
			_, _ = fmt.Fprintf(w, "    - %s\n", u)
		}
		return fmt.Errorf("validation failed: %d origin_parts reference(s) don't resolve to an origin in etymology/", len(unresolved))
	}
	_, _ = fmt.Fprintf(w, "  ✓ origin_parts: %d reference(s) resolve\n", refs)
	return nil
}

// checkCompositeOrigins checks every origin_parts reference of a composite
// bundle's definitions family against the origins its etymology family
// declares, resolving each as the Roots quiz does (quiz.ResolveOriginRef). It
// returns how many references there are and a description of each one that
// doesn't resolve, naming its file, expression and origin.
func checkCompositeOrigins(files []bundleFile, id string) (int, []string, error) {
	nbFiles := make([]notebook.NotebookFile, 0, len(files))
	for _, f := range files {
		nbFiles = append(nbFiles, notebook.NotebookFile{Family: f.Family, Path: strings.TrimPrefix(f.RelPath, f.Family+"/"), Content: f.Content})
	}
	content, err := notebook.ParseBundle(id, nbFiles)
	if err != nil {
		return 0, nil, fmt.Errorf("parse notebook: %w", err)
	}
	reader, err := notebook.NewContentReader(context.Background(), notebook.NewMemoryContent([]notebook.NotebookContent{content}), nil)
	if err != nil {
		return 0, nil, fmt.Errorf("parse notebook: %w", err)
	}
	origins, err := reader.ReadEtymologyNotebook(id)
	if err != nil {
		return 0, nil, fmt.Errorf("read etymology %q: %w", id, err)
	}

	refs := 0
	var unresolved []string
	for _, family := range content.Families {
		if family.Family != notebook.FamilyDefinitions {
			continue
		}
		for _, file := range family.Files {
			for _, d := range file.Definitions {
				for _, scene := range d.Scenes {
					for _, expr := range scene.Expressions {
						for _, ref := range expr.OriginParts {
							refs++
							if _, ok := quiz.ResolveOriginRef(origins, ref); ok {
								continue
							}
							unresolved = append(unresolved, fmt.Sprintf("%s/%s: %s → origin %s is not declared in %s/",
								family.Family, filepath.ToSlash(filepath.Clean(file.Path)), expr.Expression, describeOriginRef(ref), notebook.FamilyEtymology))
						}
					}
				}
			}
		}
	}
	return refs, unresolved, nil
}

// describeOriginRef names an origin reference with its language and sense,
// e.g. `"plumere" (Latin)`.
func describeOriginRef(ref notebook.OriginPartRef) string {
	var qualifiers []string
	for _, q := range []string{ref.Language, ref.Sense} {
		if strings.TrimSpace(q) != "" {
			qualifiers = append(qualifiers, q)
		}
	}
	if len(qualifiers) == 0 {
		return fmt.Sprintf("%q", ref.Origin)
	}
	return fmt.Sprintf("%q (%s)", ref.Origin, strings.Join(qualifiers, ", "))
}

// addSourceIssues checks the sources and source references of every notebook
// the config names (see notebook.CheckSources): an error for a reference to an
// undeclared source, a bad `sources:` key or a bad declaration, a warning for
// an unused source or a ref that can't become a link. A notebook that doesn't
// parse is left to the other checks.
func addSourceIssues(cfg *config.Config, result *notebook.ValidationResult) error {
	bundles, err := notebook.CollectBundles(configContentDirs(cfg))
	if err != nil {
		return fmt.Errorf("read notebooks: %w", err)
	}
	for _, b := range bundles {
		issues, err := notebook.CheckBundleSources(b.ID, b.Files)
		if err != nil {
			continue
		}
		for _, issue := range issues {
			ve := notebook.ValidationError{File: b.ID, Message: issue.Message}
			if issue.Warning {
				result.AddWarning(ve)
				continue
			}
			result.AddError("consistency", ve)
		}
	}
	return nil
}

// isDBConfigured returns true if the database password is set.
func isDBConfigured(cfg config.DatabaseConfig) bool {
	return cfg.Password != ""
}

// validateDBConsistency exports DB data to a temp directory and compares against YAML source.
// Returns nil result if DB is not configured.
func validateDBConsistency(ctx context.Context, cfg *config.Config) (*datasync.ValidateResult, error) {
	if !isDBConfigured(cfg.Database) {
		return nil, nil
	}

	fmt.Println("=== DB Consistency Validation ===")
	fmt.Println("Database is configured. Comparing YAML files against DB data...")

	db, err := openDB(cfg)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = db.Close() }()

	// Export DB to temp dir (read-only: only SELECTs)
	exportDir, err := os.MkdirTemp("", "langner-validate-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(exportDir) }()

	exporter := newExporterFromConfig(cfg, db, exportDir, io.Discard)
	if _, err := exporter.ExportAll(ctx); err != nil {
		return nil, fmt.Errorf("export DB data: %w", err)
	}

	// Read source YAML data
	sourceNotes, err := readNotesFromDirs(ctx,
		cfg.Notebooks.StoriesDirectories,
		cfg.Notebooks.FlashcardsDirectories,
		cfg.Notebooks.BooksDirectories,
		cfg.Notebooks.DefinitionsDirectories,
	)
	if err != nil {
		return nil, fmt.Errorf("read source notes: %w", err)
	}

	// Read exported DB data
	exportedNotes, err := readNotesFromDirs(ctx,
		[]string{filepath.Join(exportDir, "stories")},
		[]string{filepath.Join(exportDir, "flashcards")},
		[]string{filepath.Join(exportDir, "books")},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("read exported notes: %w", err)
	}

	sourceLearning := readLearningByNotebook(sourceNotes, cfg.Notebooks.LearningNotesDirectory)
	exportedLearning := readLearningByNotebook(exportedNotes, filepath.Join(exportDir, "learning_notes"))

	sourceDictCount := countDictEntries(cfg.Dictionaries.RapidAPI.CacheDirectory)
	exportedDictCount := countDictEntries(filepath.Join(exportDir, "dictionaries", "rapidapi"))

	result := datasync.ValidateRoundTrip(
		sourceNotes, exportedNotes,
		sourceLearning, exportedLearning,
		sourceDictCount, exportedDictCount,
		os.Stdout,
	)

	return result, nil
}

func displayValidationResults(result *notebook.ValidationResult) {
	totalErrors := len(result.LearningNotesErrors) + len(result.ConsistencyErrors)
	totalWarnings := len(result.Warnings)

	fmt.Println("\n=== Validation Results ===")

	// Display learning notes errors
	if len(result.LearningNotesErrors) > 0 {
		fmt.Printf("✗ Learning Notes Validation Errors (%d):\n", len(result.LearningNotesErrors))
		for _, err := range result.LearningNotesErrors {
			fmt.Printf("  - %s\n", err.Error())
		}
		fmt.Println()
	}

	// Display consistency errors
	if len(result.ConsistencyErrors) > 0 {
		fmt.Printf("✗ Consistency Validation Errors (%d):\n", len(result.ConsistencyErrors))

		// Group errors by type
		orphanedErrors := []notebook.ValidationError{}
		duplicateErrors := []notebook.ValidationError{}
		missingSceneErrors := []notebook.ValidationError{}
		dictionaryErrors := []notebook.ValidationError{}
		otherErrors := []notebook.ValidationError{}

		for _, err := range result.ConsistencyErrors {
			if strings.Contains(err.Message, "orphaned learning note") {
				orphanedErrors = append(orphanedErrors, err)
			} else if strings.Contains(err.Message, "duplicate expression") {
				duplicateErrors = append(duplicateErrors, err)
			} else if strings.Contains(err.Message, "scene") && strings.Contains(err.Message, "not found") {
				missingSceneErrors = append(missingSceneErrors, err)
			} else if strings.Contains(err.Message, "dictionary") {
				dictionaryErrors = append(dictionaryErrors, err)
			} else {
				otherErrors = append(otherErrors, err)
			}
		}

		if len(orphanedErrors) > 0 {
			fmt.Printf("\n  Orphaned learning notes (%d):\n", len(orphanedErrors))
			for _, err := range orphanedErrors {
				fmt.Printf("    - %s\n", err.Error())
			}
		}

		if len(duplicateErrors) > 0 {
			fmt.Printf("\n  Duplicate expressions (%d):\n", len(duplicateErrors))
			for _, err := range duplicateErrors {
				fmt.Printf("    - %s\n", err.Error())
			}
		}

		if len(missingSceneErrors) > 0 {
			fmt.Printf("\n  Missing or mismatched scenes (%d):\n", len(missingSceneErrors))
			for _, err := range missingSceneErrors {
				fmt.Printf("    - %s\n", err.Error())
			}
		}

		if len(dictionaryErrors) > 0 {
			fmt.Printf("\n  Dictionary reference errors (%d):\n", len(dictionaryErrors))
			for _, err := range dictionaryErrors {
				fmt.Printf("    - %s\n", err.Error())
			}
		}

		if len(otherErrors) > 0 {
			fmt.Printf("\n  Other errors (%d):\n", len(otherErrors))
			for _, err := range otherErrors {
				fmt.Printf("    - %s\n", err.Error())
			}
		}

		fmt.Println()
	}

	// Display warnings
	if len(result.Warnings) > 0 {
		fmt.Printf("⚠ Warnings (%d):\n", len(result.Warnings))

		// Group warnings
		missingLearningNotes := []notebook.ValidationError{}
		noLogsWarnings := []notebook.ValidationError{}
		otherWarnings := []notebook.ValidationError{}

		for _, warn := range result.Warnings {
			if strings.Contains(warn.Message, "missing learning note") {
				missingLearningNotes = append(missingLearningNotes, warn)
			} else if strings.Contains(warn.Message, "no learned_logs") {
				noLogsWarnings = append(noLogsWarnings, warn)
			} else {
				otherWarnings = append(otherWarnings, warn)
			}
		}

		if len(missingLearningNotes) > 0 {
			fmt.Printf("\n  Missing learning notes (%d):\n", len(missingLearningNotes))
			// Show only first 10 to avoid cluttering output
			displayCount := len(missingLearningNotes)
			if displayCount > 10 {
				displayCount = 10
			}
			for i := 0; i < displayCount; i++ {
				fmt.Printf("    - %s\n", missingLearningNotes[i].Error())
			}
			if len(missingLearningNotes) > 10 {
				fmt.Printf("    ... and %d more\n", len(missingLearningNotes)-10)
			}
		}

		if len(noLogsWarnings) > 0 {
			fmt.Printf("\n  Expressions without learning logs (%d):\n", len(noLogsWarnings))
			for _, warn := range noLogsWarnings {
				fmt.Printf("    - %s\n", warn.Error())
			}
		}

		if len(otherWarnings) > 0 {
			fmt.Printf("\n  Other warnings (%d):\n", len(otherWarnings))
			for _, warn := range otherWarnings {
				fmt.Printf("    - %s\n", warn.Error())
			}
		}

		fmt.Println()
	}

	// Display summary
	fmt.Println("=== Summary ===")
	if totalErrors == 0 && totalWarnings == 0 {
		fmt.Println("✓ All validations passed!")
	} else {
		if totalErrors > 0 {
			fmt.Printf("✗ Total errors: %d\n", totalErrors)
		}
		if totalWarnings > 0 {
			fmt.Printf("⚠ Total warnings: %d\n", totalWarnings)
		}
	}
	fmt.Println()
}
