package notebook

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
)

type Reader struct {
	indexes          map[string]Index
	flashcardIndexes map[string]FlashcardIndex
	etymologyIndexes map[string]EtymologyIndex
	// grammarsMap holds grammar annotations keyed by story id → entry title →
	// scene index → corrections (the parallel of definitionsMap for the grammar
	// quiz).
	grammarsMap map[string]map[string]map[int][]Correction
	// journalIDs marks which story ids were loaded from journal directories
	// (the learner's own writing). A journal is stored in the story format and
	// registered in `indexes` so it can be read like any story, but readers use
	// IsJournal to surface it under a dedicated "Journal" kind instead of plain
	// vocabulary.
	journalIDs       map[string]struct{}
	dictionaryMap    map[string]rapidapi.Response
	definitionsMap   DefinitionsMap
	definitionsRaw   map[string][]Definitions
	definitionsDates map[string]time.Time

	// content is set on a Reader over stored content (NewContentReader): files
	// are read from it instead of disk, and definitions books and grammars are
	// loaded on first use. definitionIDs / grammarIDs list the catalog's
	// definitions books and grammar notebooks; definitionsDone marks the books
	// already loaded.
	content         *contentCache
	definitionIDs   map[string]bool
	grammarIDs      map[string]bool
	definitionsDone map[string]bool
}

// walkIndexFiles walks a directory and loads index.yml files into the provided map
// isBook is used to mark Index entries as books (only applies to Index type)
func walkIndexFiles[T Index | FlashcardIndex](rootDir string, indexMap map[string]T, isBook bool) error {
	if rootDir == "" {
		return nil
	}

	// Skip if directory doesn't exist
	if _, err := os.Stat(rootDir); os.IsNotExist(err) {
		return nil
	}

	return filepath.Walk(rootDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if filepath.Base(path) != "index.yml" {
			return nil
		}

		index, err := readYamlFile[T](path)
		if err != nil {
			return err
		}

		// Set the path field on the index using type assertion
		// This works because both Index and FlashcardIndex have a path field
		switch v := any(&index).(type) {
		case *Index:
			if v.Kind == "Etymology" {
				return nil // Skip etymology notebooks; they are loaded separately
			}
			v.Path = filepath.Dir(path)
			v.IsBook = isBook
			indexMap[v.ID] = any(*v).(T)
		case *FlashcardIndex:
			v.Path = filepath.Dir(path)
			indexMap[v.ID] = any(*v).(T)
		}
		return nil
	})
}

func NewReader(
	storyDirectories []string,
	flashcardDirectories []string,
	booksDirectories []string,
	definitionsDirectories []string,
	etymologyDirectories []string,
	dictionaryMap map[string]rapidapi.Response,
) (*Reader, error) {
	indexes := make(map[string]Index, 0)
	etymologyIndexes := make(map[string]EtymologyIndex)

	// Scan all directories for etymology notebooks
	allDirs := make([]string, 0, len(storyDirectories)+len(flashcardDirectories)+len(etymologyDirectories))
	allDirs = append(allDirs, storyDirectories...)
	allDirs = append(allDirs, flashcardDirectories...)
	allDirs = append(allDirs, etymologyDirectories...)
	for _, dir := range allDirs {
		if err := walkEtymologyIndexFiles(dir, etymologyIndexes); err != nil {
			return nil, fmt.Errorf("walkEtymologyIndexFiles(%s) > %w", dir, err)
		}
	}

	for _, dir := range storyDirectories {
		if err := walkIndexFiles(dir, indexes, false); err != nil {
			return nil, fmt.Errorf("walkIndexFiles(story, %s) > %w", dir, err)
		}
	}

	flashcardIndexes := make(map[string]FlashcardIndex, 0)
	for _, dir := range flashcardDirectories {
		if err := walkIndexFiles(dir, flashcardIndexes, false); err != nil {
			return nil, fmt.Errorf("walkIndexFiles(flashcard, %s) > %w", dir, err)
		}
	}

	for _, dir := range booksDirectories {
		if err := walkIndexFiles(dir, indexes, true); err != nil {
			return nil, fmt.Errorf("walkIndexFiles(books, %s) > %w", dir, err)
		}
	}

	definitionsMap, definitionsRaw, definitionsDates, err := NewDefinitionsMap(definitionsDirectories)
	if err != nil {
		return nil, fmt.Errorf("NewDefinitionsMap: %w", err)
	}

	// Remove etymology indexes from story indexes to avoid parse errors
	for id := range etymologyIndexes {
		delete(indexes, id)
	}

	r := &Reader{
		indexes:          indexes,
		flashcardIndexes: flashcardIndexes,
		etymologyIndexes: etymologyIndexes,
		grammarsMap:      make(map[string]map[string]map[int][]Correction),
		journalIDs:       make(map[string]struct{}),
		dictionaryMap:    dictionaryMap,
		definitionsMap:   definitionsMap,
		definitionsRaw:   definitionsRaw,
		definitionsDates: definitionsDates,
	}
	// A composite notebook's definitions family loses the words its flashcards
	// family also has (see withoutFlashcardWords).
	for bookID, defs := range definitionsRaw {
		if _, ok := flashcardIndexes[bookID]; !ok {
			continue
		}
		delete(definitionsRaw, bookID)
		delete(definitionsMap, bookID)
		addDefinitions(r.withoutFlashcardWords(bookID, defs), bookID, definitionsMap, definitionsRaw, definitionsDates)
	}
	return r, nil
}

// GetDefinitionsBook returns the raw Definitions slice for a book ID.
// Unlike GetDefinitionsNotes (which exposes index-keyed scenes), this
// preserves the original session/scene titles so callers like the
// notebook-detail RPC can render meaningful headers.
func (r Reader) GetDefinitionsBook(bookID string) ([]Definitions, bool) {
	r.ensureDefinitions(bookID)
	defs, ok := r.definitionsRaw[bookID]
	return defs, ok && len(defs) > 0
}

// GetDefinitionsBookConcepts returns a member-expression -> head map for
// the given book ID, derived from every concepts: block declared in any
// session of the book. Used by the ingestion layer to stamp each note's
// concept_key column at import time. Returns an empty (non-nil) map when
// the book has no concepts.
func (r Reader) GetDefinitionsBookConcepts(bookID string) map[string]string {
	r.ensureDefinitions(bookID)
	result := make(map[string]string)
	defs, ok := r.definitionsRaw[bookID]
	if !ok {
		return result
	}
	for _, def := range defs {
		for _, c := range def.Concepts {
			head := c.Head
			if head == "" {
				continue
			}
			for _, expr := range c.Expressions {
				if expr == "" {
					continue
				}
				// First-writer-wins on collisions; the validator emits a
				// warning when an expression is claimed by two concepts.
				if _, already := result[expr]; already {
					continue
				}
				result[expr] = head
			}
		}
	}
	return result
}

// DefinitionConceptInfo captures the full per-concept metadata a writer
// needs to group member entries into one row in markdown / PDF output.
// Head is the canonical display anchor, Members lists every member in
// YAML declaration order (head included), and Meaning is the umbrella
// label shared by all members.
type DefinitionConceptInfo struct {
	Head    string
	Meaning string
	Members []string
	Kind    ConceptKind
}

// ConsolidatesSR reports whether the concept's members should share a
// single SR row under the head. Only `family` kind consolidates; other
// kinds exist for display/browsing only.
func (i DefinitionConceptInfo) ConsolidatesSR() bool {
	if i.Kind == "" {
		return true
	}
	return i.Kind == ConceptKindFamily
}

// GetDefinitionsBookConceptInfo returns the per-book concept lookup used
// by writers (markdown/PDF) and the export-db layer. byExpression maps
// each member expression to its head — restricted to SR-consolidating
// (family) concepts so non-family groupings stay invisible to read/save
// gates. byHead maps each head to the full concept declaration for all
// kinds, so the UI Family chip and per-concept browsing surfaces still
// see member lists for synonym / antonym / visualization groups.
func (r Reader) GetDefinitionsBookConceptInfo(bookID string) (byExpression map[string]string, byHead map[string]DefinitionConceptInfo) {
	byExpression, byHead, _ = r.getDefinitionsBookConceptIndex(bookID)
	return
}

// GetDefinitionsBookConceptByMember returns a per-member -> concept info
// map covering ALL concept kinds (family + non-family). Use this when
// a card loader needs to decorate a member card with ConceptMembers /
// ConceptMeaning for the Family-chip display regardless of whether the
// concept consolidates SR.
func (r Reader) GetDefinitionsBookConceptByMember(bookID string) map[string]DefinitionConceptInfo {
	_, _, byMember := r.getDefinitionsBookConceptIndex(bookID)
	return byMember
}

// getDefinitionsBookConceptIndex computes all three concept-lookup maps
// in one pass. byExpression is SR-consolidating (family) only;
// byMember includes all kinds for display lookups.
func (r Reader) getDefinitionsBookConceptIndex(bookID string) (byExpression map[string]string, byHead map[string]DefinitionConceptInfo, byMember map[string]DefinitionConceptInfo) {
	r.ensureDefinitions(bookID)
	byExpression = make(map[string]string)
	byHead = make(map[string]DefinitionConceptInfo)
	byMember = make(map[string]DefinitionConceptInfo)
	defs, ok := r.definitionsRaw[bookID]
	if !ok {
		return
	}
	for _, def := range defs {
		for _, c := range def.Concepts {
			if c.Head == "" || len(c.Expressions) == 0 {
				continue
			}
			members := make([]string, 0, len(c.Expressions))
			for _, e := range c.Expressions {
				if e == "" {
					continue
				}
				members = append(members, e)
			}
			kind := c.ResolvedKind()
			info := DefinitionConceptInfo{
				Head:    c.Head,
				Meaning: c.Meaning,
				Members: members,
				Kind:    kind,
			}
			if _, already := byHead[c.Head]; !already {
				byHead[c.Head] = info
			}
			for _, e := range members {
				if _, exists := byMember[e]; !exists {
					byMember[e] = info
				}
			}
			if kind != ConceptKindFamily {
				continue
			}
			for _, e := range members {
				if _, exists := byExpression[e]; !exists {
					byExpression[e] = c.Head
				}
			}
		}
	}
	return
}

func (f Reader) ReadAllStoryNotebooks() (map[string]Index, error) {
	for _, index := range f.indexes {
		_, err := f.ReadStoryNotebooks(index.ID)
		if err != nil {
			return nil, fmt.Errorf("readStoryNotebook() > %w", err)
		}
	}
	return f.indexes, nil
}

// IsBook returns true if the given ID is a book (loaded from books directories)
func (f Reader) IsBook(id string) bool {
	index, ok := f.indexes[id]
	if !ok {
		return false
	}
	return index.IsBook
}
func (f Reader) ReadAllNotes(storyID string, learningHistories map[string][]LearningHistory) ([]Note, error) {
	notebooks, err := f.ReadStoryNotebooks(storyID)
	if err != nil {
		return nil, fmt.Errorf("readStoryNotebooks() > %w", err)
	}
	learningHistory := learningHistories[storyID]

	flashCards := make([]Note, 0)
	for _, notebook := range notebooks {
		for _, scene := range notebook.Scenes {
			for _, definition := range scene.Definitions {
				for _, h := range learningHistory {
					logs := h.GetLogs(
						notebook.Event,
						scene.Title,
						definition,
					)
					if len(logs) == 0 {
						continue
					}

					// todo: Fix this!! temporary mitigation
					definition.LearnedLogs = logs
				}

				if !definition.needsToLearn() {
					continue
				}
				if err := definition.SetDetails(f.dictionaryMap, ""); err != nil {
					return nil, fmt.Errorf("definition.SetDetails() > %w", err)
				}
				if definition.Meaning == "" && len(definition.Images) == 0 {
					continue
				}

				definition.notebookDate = notebook.Date
				flashCards = append(flashCards, definition)
			}
		}
	}
	sort.Slice(flashCards, func(i, j int) bool {
		return flashCards[i].getLearnScore() < flashCards[j].getLearnScore()
	})
	return flashCards, nil
}

func (f Reader) ReadFlashcardNotebooks(flashcardID string) ([]FlashcardNotebook, error) {
	index, ok := f.flashcardIndexes[flashcardID]
	if !ok {
		return nil, fmt.Errorf("flashcard %s not found", flashcardID)
	}

	result := make([]FlashcardNotebook, 0)
	for _, notebookPath := range index.NotebookPaths {
		path := filepath.Join(index.Path, notebookPath)

		notebooks, err := readContent[[]FlashcardNotebook](&f, path)
		if err != nil {
			return nil, fmt.Errorf("readYamlFile(%s) > %w", path, err)
		}

		index.Notebooks = append(index.Notebooks, notebooks...)
		result = append(result, notebooks...)
	}
	f.flashcardIndexes[flashcardID] = index
	return result, nil
}

func (f Reader) ReadAllFlashcardNotebooks() (map[string]FlashcardIndex, error) {
	for _, index := range f.flashcardIndexes {
		_, err := f.ReadFlashcardNotebooks(index.ID)
		if err != nil {
			return nil, fmt.Errorf("ReadFlashcardNotebooks() > %w", err)
		}
	}
	return f.flashcardIndexes, nil
}

func (f Reader) GetFlashcardIndexes() map[string]FlashcardIndex {
	return f.flashcardIndexes
}

func (f Reader) GetStoryIndexes() map[string]Index {
	return f.indexes
}

// LoadJournals registers journal notebooks from the given directories. A
// journal is stored in the story format, so it is added to the story `indexes`
// (making it readable via ReadStoryNotebooks and loadable by GetNotebookDetail)
// and its id is recorded so IsJournal can distinguish it from a plain story.
// Opt-in, like LoadGrammars; a missing directory is tolerated.
func (f Reader) LoadJournals(journalDirectories []string) error {
	for _, dir := range journalDirectories {
		if dir == "" {
			continue
		}
		journalIndexes := make(map[string]Index)
		if err := walkIndexFiles(dir, journalIndexes, false); err != nil {
			return fmt.Errorf("walkIndexFiles(journal, %s) > %w", dir, err)
		}
		for id, index := range journalIndexes {
			f.indexes[id] = index
			f.journalIDs[id] = struct{}{}
		}
	}
	return nil
}

// IsJournal reports whether the given story id was loaded from a journal
// directory (the learner's own writing) rather than a regular story directory.
func (f Reader) IsJournal(id string) bool {
	_, ok := f.journalIDs[id]
	return ok
}
