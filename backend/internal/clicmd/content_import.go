package clicmd

import (
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/jmoiron/sqlx"

	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/datasync"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// familyKinds is the notebooks.kind a single-family catalog notebook is
// registered with.
var familyKinds = map[string]string{
	notebook.FamilyStories:     "story",
	notebook.FamilyFlashcards:  "flashcard",
	notebook.FamilyBooks:       "book",
	notebook.FamilyDefinitions: "definitions",
	notebook.FamilyEtymology:   "etymology",
	notebook.FamilyJournals:    "journal",
	notebook.FamilyGrammars:    "grammar",
}

// configContentDirs returns the configured notebook directories.
func configContentDirs(cfg *config.Config) notebook.ContentDirs {
	return notebook.ContentDirs{
		Stories:     cfg.Notebooks.StoriesDirectories,
		Flashcards:  cfg.Notebooks.FlashcardsDirectories,
		Books:       cfg.Notebooks.BooksDirectories,
		Definitions: cfg.Notebooks.DefinitionsDirectories,
		Etymology:   cfg.Notebooks.EtymologyDirectories,
		Journals:    cfg.Notebooks.JournalsDirectories,
		Grammars:    cfg.Notebooks.GrammarsDirectories,
	}
}

// ImportShippedContent reads every notebook under the configured notebook
// directories (the shipped example catalog) and stores it in Postgres under its
// EXISTING id, with the notes its words need. It is the content step of
// reset-db, seed-e2e and the e2e seed endpoint; a running deployment's
// notebooks are updated with `langner notebooks push` instead. The directories
// are only an import source; the server reads content from Postgres. A notebook
// is skipped when it is stored at the same bundle hash AND its content rows
// were built from that hash, unless its id is in force. Returns the number of
// notebooks stored (updated).
func ImportShippedContent(ctx context.Context, cfg *config.Config, db *sqlx.DB, out io.Writer, force ...string) (int, error) {
	bundles, err := notebook.CollectBundles(configContentDirs(cfg))
	if err != nil {
		return 0, err
	}
	store := notebook.NewNotebookStore(db)
	updated := 0
	for _, b := range bundles {
		if !slices.Contains(force, b.ID) {
			current, err := store.ContentCurrent(ctx, b.ID, notebook.HashBundle(b.Files))
			if err != nil {
				return updated, err
			}
			if current {
				continue
			}
		}
		kind := familyKinds[b.Families[0]]
		if len(b.Families) > 1 {
			kind = "composite"
		}
		name := b.Name
		if name == "" {
			name = b.ID
		}
		if err := storeShippedNotebook(ctx, db, store, kind, name, b.ID, b.Files); err != nil {
			return updated, err
		}
		updated++
		if out != nil {
			_, _ = fmt.Fprintf(out, "imported %s (%d file(s) across %d family/-ies)\n", b.ID, len(b.Files), len(b.Families))
		}
	}
	return updated, nil
}

// storeShippedNotebook parses a catalog notebook's files and stores them, with
// its notes.
func storeShippedNotebook(ctx context.Context, db *sqlx.DB, store *notebook.NotebookStore, kind, name, id string, files []notebook.NotebookFile) error {
	content, err := notebook.ParseBundle(id, files)
	if err != nil {
		return fmt.Errorf("parse notebook %q: %w", id, err)
	}
	if err := store.ImportShippedBundle(ctx, kind, name, notebook.HashBundle(files), notebook.BundleBytes(files), content); err != nil {
		return fmt.Errorf("import notebook %q: %w", id, err)
	}
	if _, err := datasync.EnsureContentNotes(ctx, db, content); err != nil {
		return fmt.Errorf("create notes of notebook %q: %w", id, err)
	}
	return nil
}
