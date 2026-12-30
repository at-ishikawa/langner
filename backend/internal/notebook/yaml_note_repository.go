package notebook

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CanonicalNoteKey returns the identity components a note is deduplicated and
// uniqueness-checked by, matching the DB's partial-unique model:
//
//   - an id-bearing note (senseID != "") is unique by sense_id ALONE — index
//     notes_sense_id_key ON notes(sense_id) WHERE sense_id <> ” — so usage
//     and entry are dropped from the key;
//   - an id-less note is unique by (usage, entry) — index
//     notes_usage_entry_legacy_key ON notes("usage", entry) WHERE sense_id =
//     ” — so those two carry the key (each caller applies its own casing).
//
// Both the YAML reader dedup and the importer classify/cache MUST key notes
// through this ONE function (learning-history invariants L1/L2). A word the
// same sense_id claims from two notebooks — even when its surface usage/entry
// differs per notebook (an inflected form in a story vs the base form in a
// definitions book, or with vs without a `definition:` field) — then collapses
// to a single canonical note on every side. Keying by (sense_id, usage, entry)
// instead let two such records reach BatchCreate, which tripped
// `duplicate key value violates unique constraint notes_sense_id_key` (23505).
func CanonicalNoteKey(senseID, usage, entry string) (string, string, string) {
	if senseID != "" {
		return senseID, "", ""
	}
	return "", usage, entry
}

// NoteIdentity is how content import matches a word to its notes row: the
// CanonicalNoteKey with usage and entry lowercased. The importer that creates
// a notebook's word links and the push that removes its stale ones both key
// words by it, so they agree on which word a link belongs to (L2).
type NoteIdentity struct{ SenseID, Usage, Entry string }

// NewNoteIdentity returns the identity of a word.
func NewNoteIdentity(senseID, usage, entry string) NoteIdentity {
	id, u, e := CanonicalNoteKey(senseID, usage, entry)
	return NoteIdentity{id, strings.ToLower(u), strings.ToLower(e)}
}

// notebookKey groups notes by (NotebookType, NotebookID).
type notebookKey struct {
	notebookType string
	notebookID   string
}

// noteWithNN pairs a converted Note with its NotebookNote metadata.
type noteWithNN struct {
	note Note
	nn   NotebookNote
}

// YAMLNoteRepository reads notes from YAML files via a Reader and writes
// NoteRecord slices to YAML files in a directory structure matching the import format.
type YAMLNoteRepository struct {
	reader    *Reader
	outputDir string
	defsDir   string

	// conflicts holds the id-less content conflicts detected by the last
	// FindAll (same spelling, no id, different meanings). FindAll itself does
	// NOT error on these — the reader still collapses duplicates so read-only
	// callers (assign-ids, the roundtrip diff) keep working; only import gates
	// on them via DuplicateWordConflicts.
	conflicts []DuplicateWord

	// oversizedSenseIDs holds notes whose `id:` exceeds MaxSenseIDLen, found by
	// the last FindAll. Same contract as conflicts: recorded, not errored;
	// only import gates on them via OversizedSenseIDs.
	oversizedSenseIDs []OversizedSenseID
}

// OversizedSenseIDs returns the notes whose `id:` is too long for the
// notes.sense_id column, found by the most recent FindAll. The importer aborts
// with an OversizedSenseIDError when any are present, before the DB write.
func (r *YAMLNoteRepository) OversizedSenseIDs() []OversizedSenseID {
	return r.oversizedSenseIDs
}

// DuplicateWordConflicts returns the id-less content conflicts found by the
// most recent FindAll. The importer calls this after FindAll and aborts with a
// DuplicateWordsError when any are present, so the user fixes them by adding
// distinct `id:`s. Read-only callers ignore it.
func (r *YAMLNoteRepository) DuplicateWordConflicts() []DuplicateWord {
	return r.conflicts
}

// NewYAMLNoteRepository creates a new YAMLNoteRepository for reading.
func NewYAMLNoteRepository(reader *Reader) *YAMLNoteRepository {
	return &YAMLNoteRepository{reader: reader}
}

func NewYAMLNoteRepositoryWithDefsDir(defsDir string) *YAMLNoteRepository {
	return &YAMLNoteRepository{defsDir: defsDir}
}

// NewYAMLNoteRepositoryWriter creates a new YAMLNoteRepository for writing.
func NewYAMLNoteRepositoryWriter(outputDir string) *YAMLNoteRepository {
	return &YAMLNoteRepository{outputDir: outputDir}
}

// FindByID is not supported for YAML-based repositories.
func (r *YAMLNoteRepository) FindByID(_ context.Context, _ int64) (*NoteRecord, error) {
	return nil, fmt.Errorf("FindByID is not supported for YAML note repository")
}

// FindByIDs is unsupported for YAML (no DB ids), like FindByID.
func (r *YAMLNoteRepository) FindByIDs(_ context.Context, _ []int64) ([]NoteRecord, error) {
	return nil, fmt.Errorf("FindByIDs is not supported for YAML note repository")
}

// FindIDsBySenseIDs is unsupported for YAML (no DB ids). Returns empty so the
// interface is satisfied; the DB side (MultiNoteRepository.secondary) answers it.
func (r *YAMLNoteRepository) FindIDsBySenseIDs(_ context.Context, _ []string) (map[string]int64, error) {
	return map[string]int64{}, nil
}

// FindAll reads all story and flashcard notebooks, converts each YAML Note
// to a NoteRecord, and deduplicates by (Usage, Entry) key.
func (r *YAMLNoteRepository) FindAll(ctx context.Context) ([]NoteRecord, error) {
	if r.reader == nil {
		// Constructed via NewYAMLNoteRepositoryWithDefsDir / Writer — no
		// reader configured. Treat as an empty, read-only repository
		// instead of panicking.
		return nil, nil
	}
	storyIndexes, err := r.reader.ReadAllStoryNotebooks()
	if err != nil {
		return nil, fmt.Errorf("read all story notebooks: %w", err)
	}

	flashcardIndexes, err := r.reader.ReadAllFlashcardNotebooks()
	if err != nil {
		return nil, fmt.Errorf("read all flashcard notebooks: %w", err)
	}

	// Dedup key comes from CanonicalNoteKey: an id-bearing note dedups by its
	// sense_id ALONE (so the same sense claimed by two notebooks collapses to
	// one record even if its surface usage/entry differs per notebook — the DB
	// is unique on sense_id alone); id-less legacy notes keep deduping by
	// (usage, entry).
	type noteKey struct{ id, usage, entry string }
	type nnKey struct{ notebookType, notebookID, group, subgroup string }
	noteMap := make(map[noteKey]*NoteRecord)
	nnSeen := make(map[noteKey]map[nnKey]bool)
	var order []noteKey

	// Track id-less words declared in multiple places so the importer can
	// reject a genuine homograph the author forgot to disambiguate (same
	// spelling, no id, different meanings). Identical-meaning duplicates are
	// left to collapse silently — a plain word listed in two notebooks.
	conflicts := newIdlessConflictTracker()
	// Track notes whose `id:` is too long for the sense_id column so the
	// importer can reject them with a readable message instead of a raw 22001.
	oversized := newOversizedSenseIDTracker()

	addNote := func(note Note, notebookType, notebookID, group, subgroup, conceptKey string) {
		rec := convertNoteToRecord(note, notebookType, notebookID, group, subgroup)
		rec.ConceptKey = conceptKey
		id, u, e := CanonicalNoteKey(rec.SenseID, rec.Usage, rec.Entry)
		key := noteKey{id, u, e}
		if rec.SenseID == "" {
			conflicts.record(rec.Usage, notebookID, rec.Meaning)
		} else {
			oversized.record(rec.SenseID, rec.Usage, notebookID)
		}

		existing, ok := noteMap[key]
		if !ok {
			noteMap[key] = &rec
			seen := make(map[nnKey]bool, len(rec.NotebookNotes))
			for _, nn := range rec.NotebookNotes {
				seen[nnKey{nn.NotebookType, nn.NotebookID, nn.Group, nn.Subgroup}] = true
			}
			nnSeen[key] = seen
			order = append(order, key)
			return
		}

		// Dedup repeat NotebookNotes for the same expression. Two paths
		// produce the same (type, id, group, subgroup) tuple: the
		// MergeDefinitionsIntoNotebooks pass appends a definitions-YAML
		// note onto the matching story-book scene, so the story-book
		// walk visits the same expression once per source. Without
		// dedup, classifyRecord's new-note branch passes the duplicates
		// straight to BatchCreate, which trips the notebook_notes
		// unique key on (note_id, notebook_type, notebook_id, group).
		seen := nnSeen[key]
		for _, nn := range rec.NotebookNotes {
			k := nnKey{nn.NotebookType, nn.NotebookID, nn.Group, nn.Subgroup}
			if seen[k] {
				continue
			}
			seen[k] = true
			existing.NotebookNotes = append(existing.NotebookNotes, nn)
		}
		// An expression can be visited from a story walk (no concept) and
		// later from a definitions-book walk (where the concept is
		// declared). Adopt the first non-empty concept_key seen.
		if existing.ConceptKey == "" && rec.ConceptKey != "" {
			existing.ConceptKey = rec.ConceptKey
		}
	}

	// Sort story index keys for deterministic ordering
	storyKeys := make([]string, 0, len(storyIndexes))
	for k := range storyIndexes {
		storyKeys = append(storyKeys, k)
	}
	sort.Strings(storyKeys)

	// Walk story/book indexes
	for _, indexID := range storyKeys {
		index := storyIndexes[indexID]
		notebookType := "story"
		if index.IsBook {
			notebookType = "book"
		}

		for _, storyNotebooks := range index.Notebooks {
			for _, sn := range storyNotebooks {
				for _, scene := range sn.Scenes {
					for _, def := range scene.Definitions {
						addNote(def, notebookType, indexID, sn.Event, scene.Title, "")
					}
				}
			}
		}
	}

	// Sort flashcard index keys for deterministic ordering
	flashcardKeys := make([]string, 0, len(flashcardIndexes))
	for k := range flashcardIndexes {
		flashcardKeys = append(flashcardKeys, k)
	}
	sort.Strings(flashcardKeys)

	// Walk flashcard indexes
	for _, flashcardID := range flashcardKeys {
		flashcardIndex := flashcardIndexes[flashcardID]
		for _, fn := range flashcardIndex.Notebooks {
			for _, card := range fn.Cards {
				addNote(card, "flashcard", flashcardID, fn.Title, "", "")
			}
		}
	}

	// Walk definitions books — these are reference vocabularies (e.g.
	// Word Power Made Easy) loaded via DefinitionsDirectories. Without
	// this pass, import-db wouldn't materialise their notes in the DB,
	// and the notebook detail page couldn't surface per-word skip
	// controls for them. The bookID matches the request's notebook_id.
	//
	// Skip bookIDs that are also story indexes — some books (e.g.
	// epistolary novels) appear under both books/ and definitions/books/,
	// and we'd otherwise emit two notebook_notes rows with identical
	// (note_id, notebook_type=book, notebook_id, group) tuples and trip the
	// DB unique key. A flashcard notebook's definitions family (composite
	// notebook) has words of its own: the reader already dropped any word
	// its flashcards also have.
	bookIDs := r.reader.GetDefinitionsBookIDs()
	sort.Strings(bookIDs)
	for _, bookID := range bookIDs {
		if _, isStory := storyIndexes[bookID]; isStory {
			continue
		}
		books, ok := r.reader.GetDefinitionsBook(bookID)
		if !ok {
			continue
		}
		conceptByExpression := r.reader.GetDefinitionsBookConcepts(bookID)
		for _, book := range books {
			group := book.Metadata.Title
			if group == "" {
				group = book.Metadata.Notebook
			}
			for _, scene := range book.Scenes {
				for _, expr := range scene.Expressions {
					conceptKey := conceptByExpression[expr.Expression]
					if conceptKey == "" && expr.Definition != "" {
						conceptKey = conceptByExpression[expr.Definition]
					}
					addNote(expr, "book", bookID, group, scene.Metadata.Title, conceptKey)
				}
			}
		}
	}

	r.conflicts = conflicts.conflicts()
	r.oversizedSenseIDs = oversized.oversized()

	result := make([]NoteRecord, 0, len(order))
	for _, key := range order {
		result = append(result, *noteMap[key])
	}
	return result, nil
}

func convertNoteToRecord(note Note, notebookType, notebookID, group, subgroup string) NoteRecord {
	entry := note.Definition
	if entry == "" {
		entry = note.Expression
	}

	images := make([]NoteImage, len(note.Images))
	for i, img := range note.Images {
		images[i] = NoteImage{URL: img, SortOrder: i}
	}

	references := make([]NoteReference, len(note.References))
	for i, ref := range note.References {
		references[i] = NoteReference{Link: ref.URL, Description: ref.Description, SortOrder: i}
	}

	return NoteRecord{
		SenseID:          note.ID,
		Usage:            note.Expression,
		Entry:            entry,
		Meaning:          note.Meaning,
		Level:            string(note.Level),
		DictionaryNumber: note.DictionaryNumber,
		Images:           images,
		References:       references,
		NotebookNotes: []NotebookNote{
			{NotebookType: notebookType, NotebookID: notebookID, Group: group, Subgroup: subgroup},
		},
	}
}

// WriteAll converts NoteRecords to YAML files grouped by notebook.
func (r *YAMLNoteRepository) WriteAll(notes []NoteRecord) error {
	grouped := make(map[notebookKey][]noteWithNN)
	var keys []notebookKey
	seenKeys := make(map[notebookKey]bool)

	for _, rec := range notes {
		note := convertRecordToNote(rec)
		for _, nn := range rec.NotebookNotes {
			key := notebookKey{notebookType: nn.NotebookType, notebookID: nn.NotebookID}
			if !seenKeys[key] {
				seenKeys[key] = true
				keys = append(keys, key)
			}
			grouped[key] = append(grouped[key], noteWithNN{note: note, nn: nn})
		}
	}

	// Sort keys for deterministic output
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].notebookType != keys[j].notebookType {
			return keys[i].notebookType < keys[j].notebookType
		}
		return keys[i].notebookID < keys[j].notebookID
	})

	for _, key := range keys {
		entries := grouped[key]
		switch key.notebookType {
		case "story", "book":
			if err := r.writeStoryNotebook(key, entries); err != nil {
				return fmt.Errorf("write story notebook %s: %w", key.notebookID, err)
			}
		case "flashcard":
			if err := r.writeFlashcardNotebook(key, entries); err != nil {
				return fmt.Errorf("write flashcard notebook %s: %w", key.notebookID, err)
			}
		}
	}

	return nil
}

func (r *YAMLNoteRepository) writeStoryNotebook(key notebookKey, entries []noteWithNN) error {
	// Group by Group (Event) then Subgroup (Scene Title)
	type sceneKey struct {
		event string
		scene string
	}

	eventOrder := make(map[string]int)
	sceneOrder := make(map[sceneKey]int)
	var eventCounter, sceneCounter int

	notebookMap := make(map[string]map[string][]Note)
	for _, e := range entries {
		event := e.nn.Group
		scene := e.nn.Subgroup

		if _, ok := eventOrder[event]; !ok {
			eventOrder[event] = eventCounter
			eventCounter++
		}
		sk := sceneKey{event, scene}
		if _, ok := sceneOrder[sk]; !ok {
			sceneOrder[sk] = sceneCounter
			sceneCounter++
		}

		if notebookMap[event] == nil {
			notebookMap[event] = make(map[string][]Note)
		}
		notebookMap[event][scene] = append(notebookMap[event][scene], e.note)
	}

	// Sort events deterministically by insertion order
	events := make([]string, 0, len(notebookMap))
	for event := range notebookMap {
		events = append(events, event)
	}
	sort.Slice(events, func(i, j int) bool {
		return eventOrder[events[i]] < eventOrder[events[j]]
	})

	var storyNotebooks []StoryNotebook
	for _, event := range events {
		scenes := notebookMap[event]

		// Sort scenes deterministically by insertion order
		sceneNames := make([]string, 0, len(scenes))
		for scene := range scenes {
			sceneNames = append(sceneNames, scene)
		}
		sort.Slice(sceneNames, func(i, j int) bool {
			return sceneOrder[sceneKey{event, sceneNames[i]}] < sceneOrder[sceneKey{event, sceneNames[j]}]
		})

		var storyScenes []StoryScene
		for _, sceneName := range sceneNames {
			storyScenes = append(storyScenes, StoryScene{
				Title:       sceneName,
				Definitions: scenes[sceneName],
			})
		}

		storyNotebooks = append(storyNotebooks, StoryNotebook{
			Event:  event,
			Scenes: storyScenes,
		})
	}

	// Determine directory name based on type
	dirName := "stories"
	if key.notebookType == "book" {
		dirName = "books"
	}
	dir := filepath.Join(r.outputDir, dirName, key.notebookID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}

	// Write index.yml
	index := Index{
		ID:            key.notebookID,
		Kind:          key.notebookType,
		Name:          key.notebookID,
		NotebookPaths: []string{"./notebooks.yml"},
	}
	if err := WriteYamlFile(filepath.Join(dir, "index.yml"), index); err != nil {
		return fmt.Errorf("write index.yml: %w", err)
	}

	// Write notebooks.yml
	if err := WriteYamlFile(filepath.Join(dir, "notebooks.yml"), storyNotebooks); err != nil {
		return fmt.Errorf("write notebooks.yml: %w", err)
	}

	return nil
}

func (r *YAMLNoteRepository) writeFlashcardNotebook(key notebookKey, entries []noteWithNN) error {
	// Group by Group (Title)
	titleOrder := make(map[string]int)
	var titleCounter int
	notebookMap := make(map[string][]Note)

	for _, e := range entries {
		title := e.nn.Group
		if _, ok := titleOrder[title]; !ok {
			titleOrder[title] = titleCounter
			titleCounter++
		}
		notebookMap[title] = append(notebookMap[title], e.note)
	}

	// Sort titles deterministically by insertion order
	titles := make([]string, 0, len(notebookMap))
	for title := range notebookMap {
		titles = append(titles, title)
	}
	sort.Slice(titles, func(i, j int) bool {
		return titleOrder[titles[i]] < titleOrder[titles[j]]
	})

	var flashcardNotebooks []FlashcardNotebook
	for _, title := range titles {
		flashcardNotebooks = append(flashcardNotebooks, FlashcardNotebook{
			Title: title,
			Cards: notebookMap[title],
		})
	}

	dir := filepath.Join(r.outputDir, "flashcards", key.notebookID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}

	// Write index.yml
	index := FlashcardIndex{
		ID:            key.notebookID,
		Name:          key.notebookID,
		NotebookPaths: []string{"./cards.yml"},
	}
	if err := WriteYamlFile(filepath.Join(dir, "index.yml"), index); err != nil {
		return fmt.Errorf("write index.yml: %w", err)
	}

	// Write cards.yml
	if err := WriteYamlFile(filepath.Join(dir, "cards.yml"), flashcardNotebooks); err != nil {
		return fmt.Errorf("write cards.yml: %w", err)
	}

	return nil
}

func convertRecordToNote(rec NoteRecord) Note {
	definition := rec.Entry
	if definition == rec.Usage {
		definition = ""
	}

	var images []string
	if len(rec.Images) > 0 {
		sorted := make([]NoteImage, len(rec.Images))
		copy(sorted, rec.Images)
		sort.Slice(sorted, func(i, j int) bool {
			return sorted[i].SortOrder < sorted[j].SortOrder
		})
		images = make([]string, len(sorted))
		for i, img := range sorted {
			images[i] = img.URL
		}
	}

	var references []Reference
	if len(rec.References) > 0 {
		sorted := make([]NoteReference, len(rec.References))
		copy(sorted, rec.References)
		sort.Slice(sorted, func(i, j int) bool {
			return sorted[i].SortOrder < sorted[j].SortOrder
		})
		references = make([]Reference, len(sorted))
		for i, ref := range sorted {
			references[i] = Reference{URL: ref.Link, Description: ref.Description}
		}
	}

	return Note{
		ID:               rec.SenseID,
		Expression:       rec.Usage,
		Definition:       definition,
		Meaning:          rec.Meaning,
		Level:            ExpressionLevel(rec.Level),
		DictionaryNumber: rec.DictionaryNumber,
		Images:           images,
		References:       references,
	}
}

func (r *YAMLNoteRepository) Create(_ context.Context, note *NoteRecord) error {
	defsDir := note.DefinitionsDir
	if defsDir == "" {
		defsDir = r.defsDir
	}
	notebookID := ""
	if len(note.NotebookNotes) > 0 {
		notebookID = note.NotebookNotes[0].NotebookID
	}
	if defsDir == "" || notebookID == "" {
		return fmt.Errorf("DefinitionsDir and NotebookID required")
	}
	filePath := filepath.Join(defsDir, filepath.FromSlash(notebookID)+".yml")
	if err := os.MkdirAll(filepath.Dir(filePath), 0755); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}
	newNote := Note{Expression: note.Usage, Meaning: note.Meaning, PartOfSpeech: note.PartOfSpeech, Examples: ExamplesFromStrings(note.Examples)}
	var definitions []Definitions
	if data, err := os.ReadFile(filePath); err == nil && len(data) > 0 {
		existing, err := ReadDefinitionsFromBytes(data)
		if err != nil {
			return fmt.Errorf("read existing definitions: %w", err)
		}
		definitions = existing
	}
	found := false
	for i, def := range definitions {
		key := def.Metadata.Notebook
		if key == "" {
			key = def.Metadata.Title
		}
		if key != note.NotebookFile {
			continue
		}
		found = true
		sceneFound := false
		for j, scene := range def.Scenes {
			if scene.Metadata.GetIndex() == note.SceneIndex {
				definitions[i].Scenes[j].Expressions = append(definitions[i].Scenes[j].Expressions, newNote)
				sceneFound = true
				break
			}
		}
		if !sceneFound {
			definitions[i].Scenes = append(definitions[i].Scenes, DefinitionsScene{Metadata: DefinitionsSceneMetadata{Index: note.SceneIndex}, Expressions: []Note{newNote}})
		}
		break
	}
	if !found {
		definitions = append(definitions, Definitions{Metadata: DefinitionsMetadata{Notebook: note.NotebookFile}, Scenes: []DefinitionsScene{{Metadata: DefinitionsSceneMetadata{Index: note.SceneIndex}, Expressions: []Note{newNote}}}})
	}
	if err := WriteYamlFile(filePath, definitions); err != nil {
		return fmt.Errorf("write definitions: %w", err)
	}
	return nil
}

func (r *YAMLNoteRepository) Delete(_ context.Context, notebookID string, expression string) error {
	if r.defsDir == "" {
		return fmt.Errorf("definitions directory not configured")
	}
	filePath := filepath.Join(r.defsDir, filepath.FromSlash(notebookID)+".yml")
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read definitions: %w", err)
	}
	definitions, err := ReadDefinitionsFromBytes(data)
	if err != nil {
		return fmt.Errorf("read definitions: %w", err)
	}
	for i := range definitions {
		for j := range definitions[i].Scenes {
			var remaining []Note
			for _, n := range definitions[i].Scenes[j].Expressions {
				if !strings.EqualFold(n.Expression, expression) {
					remaining = append(remaining, n)
				}
			}
			definitions[i].Scenes[j].Expressions = remaining
		}
	}
	if err := WriteYamlFile(filePath, definitions); err != nil {
		return fmt.Errorf("write definitions: %w", err)
	}
	return nil
}

func (r *YAMLNoteRepository) BatchCreate(_ context.Context, _ []*NoteRecord) error {
	return fmt.Errorf("not supported")
}
func (r *YAMLNoteRepository) BatchUpdate(_ context.Context, _ []*NoteRecord, _ []NotebookNote) error {
	return fmt.Errorf("not supported")
}
func (r *YAMLNoteRepository) BatchDeleteNotes(_ context.Context, _ []int64) error {
	return fmt.Errorf("not supported")
}
func (r *YAMLNoteRepository) BatchDeleteNotebookNotes(_ context.Context, _ []int64) error {
	return fmt.Errorf("not supported")
}
