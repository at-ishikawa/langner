package notebook

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
)

// CatalogEntry describes one family of a stored notebook without its content:
// enough for a Reader to list notebooks and know which files each has.
type CatalogEntry struct {
	NotebookID string
	Family     string
	Kind       string
	Name       string
	Paths      []string
	// LatestDate is the newest session date (etymology families only).
	LatestDate time.Time
	// Version changes whenever the notebook's content is replaced.
	Version string
}

// ContentLoader is where a content Reader gets notebooks from: the Postgres
// content tables on the server, an in-memory set in tests.
type ContentLoader interface {
	Catalog(ctx context.Context) ([]CatalogEntry, error)
	Load(ctx context.Context, ids []string) ([]NotebookContent, error)
}

// OutlineLoader is an optional ContentLoader capability: LoadOutline returns
// the notebooks without the text of their story lines. A scene that has lines
// keeps one empty statement, so code that only asks whether a scene has text
// still gets the same answer. Loaders without it serve outlines with Load.
type OutlineLoader interface {
	LoadOutline(ctx context.Context, ids []string) ([]NotebookContent, error)
}

// DictionarySource returns the stored dictionary entries for words. A note
// whose meaning comes from the dictionary (dictionary_number set) resolves
// through it.
type DictionarySource interface {
	Responses(ctx context.Context, words []string) (map[string]rapidapi.Response, error)
}

// contentCache holds the notebooks a content Reader has loaded so far. A
// notebook is loaded the first time one of its files is read, together with
// the dictionary entries its words need.
type contentCache struct {
	ctx        context.Context
	loader     ContentLoader
	dictionary DictionarySource
	// outline loads notebooks without their story line text (OutlineLoader).
	outline bool
	// dictionaryOnDemand fetches dictionary entries only through
	// Reader.LoadDictionary, not with each notebook.
	dictionaryOnDemand bool

	mu     sync.Mutex
	loaded map[string]*NotebookContent
	// words is the Reader's dictionary map, filled as notebooks load.
	words map[string]rapidapi.Response
}

func (c *contentCache) get(id string) (*NotebookContent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if nc, ok := c.loaded[id]; ok {
		return nc, nil
	}
	if err := c.loadLocked([]string{id}); err != nil {
		return nil, err
	}
	return c.loaded[id], nil
}

// preload loads every id not loaded yet in one round of queries.
func (c *contentCache) preload(ids []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var missing []string
	for _, id := range ids {
		if _, ok := c.loaded[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return c.loadLocked(missing)
}

func (c *contentCache) loadLocked(ids []string) error {
	load := c.loader.Load
	if ol, ok := c.loader.(OutlineLoader); ok && c.outline {
		load = ol.LoadOutline
	}
	contents, err := load(c.ctx, ids)
	if err != nil {
		return fmt.Errorf("load notebook content %v: %w", ids, err)
	}
	for i := range contents {
		c.loaded[contents[i].ID] = &contents[i]
	}
	if c.dictionary != nil && !c.dictionaryOnDemand {
		if err := c.loadDictionaryLocked(contents); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if _, ok := c.loaded[id]; !ok {
			c.loaded[id] = &NotebookContent{ID: id} // deleted since the catalog was read
		}
	}
	return nil
}

// loadDictionaryLocked fetches the dictionary entries the loaded notebooks'
// dictionary-backed words need.
func (c *contentCache) loadDictionaryLocked(contents []NotebookContent) error {
	var notes []Note
	for _, nc := range contents {
		for _, fc := range nc.Families {
			for _, f := range fc.Files {
				notes = append(notes, StoryNotes(f.Stories)...)
				notes = append(notes, FlashcardNotes(f.Flashcards)...)
				for _, def := range f.Definitions {
					for _, scene := range def.Scenes {
						notes = append(notes, scene.Expressions...)
					}
				}
			}
		}
	}
	return c.fetchWordsLocked(notes)
}

// fetchWordsLocked fetches the dictionary entries of the dictionary-backed
// notes that are not fetched yet.
func (c *contentCache) fetchWordsLocked(notes []Note) error {
	var words []string
	for _, n := range notes {
		if n.DictionaryNumber <= 0 {
			continue
		}
		w := n.Definition
		if w == "" {
			w = n.Expression
		}
		if _, ok := c.words[w]; !ok {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return nil
	}
	found, err := c.dictionary.Responses(c.ctx, words)
	if err != nil {
		return fmt.Errorf("load dictionary entries: %w", err)
	}
	for w, resp := range found {
		c.words[w] = resp
	}
	return nil
}

// StoryNotes returns the definitions of every scene of stories.
func StoryNotes(stories []StoryNotebook) []Note {
	var notes []Note
	for _, nb := range stories {
		for _, scene := range nb.Scenes {
			notes = append(notes, scene.Definitions...)
		}
	}
	return notes
}

// FlashcardNotes returns the cards of every deck.
func FlashcardNotes(decks []FlashcardNotebook) []Note {
	var notes []Note
	for _, deck := range decks {
		notes = append(notes, deck.Cards...)
	}
	return notes
}

// LoadDictionary fetches the dictionary entries the given notes need that the
// Reader has not fetched yet, so Dictionary() resolves them. It only fetches
// for a Reader built with NewContentReaderDictionaryOnDemand; the others
// already have their entries.
func (r *Reader) LoadDictionary(notes []Note) error {
	if r.content == nil || r.content.dictionary == nil || !r.content.dictionaryOnDemand {
		return nil
	}
	r.content.mu.Lock()
	defer r.content.mu.Unlock()
	return r.content.fetchWordsLocked(notes)
}

// file returns the parsed file at a content path: <family>/<notebook id>/<file>.
func (c *contentCache) file(p string) (ContentFile, error) {
	parts := strings.SplitN(path.Clean(p), "/", 3)
	if len(parts) != 3 {
		return ContentFile{}, fmt.Errorf("content path %s: want <family>/<id>/<file>", p)
	}
	nc, err := c.get(parts[1])
	if err != nil {
		return ContentFile{}, err
	}
	fc := nc.Family(parts[0])
	if fc == nil {
		return ContentFile{}, fmt.Errorf("content path %s: notebook has no %s", p, parts[0])
	}
	for _, f := range fc.Files {
		if path.Clean(f.Path) == parts[2] {
			return f, nil
		}
	}
	return ContentFile{}, fmt.Errorf("content path %s: no such file", p)
}

// readContent reads a notebook file as T: from the content cache for a content
// Reader, from disk for a directory Reader. Reading a file as a type it is not
// fails, exactly as decoding the YAML into the wrong type does.
func readContent[T any](r *Reader, p string) (T, error) {
	if r == nil || r.content == nil {
		return readYamlFile[T](p)
	}
	var zero T
	f, err := r.content.file(p)
	if err != nil {
		return zero, err
	}
	v, ok := f.value().(T)
	if !ok {
		return zero, fmt.Errorf("content path %s is a %s file", p, f.Shape)
	}
	// Loaded content can be shared (CachedContent), and readers modify what
	// they read, so each read gets its own copy.
	return deepCopy(v), nil
}

// NewContentReader builds a Reader over stored notebook content. It reads only
// the catalog up front; a notebook's content is loaded the first time it is
// read (or by Preload), with the dictionary entries its words need from
// dictionary (nil: none), so a request touches only the notebooks it uses.
func NewContentReader(ctx context.Context, loader ContentLoader, dictionary DictionarySource) (*Reader, error) {
	return newContentReader(ctx, loader, dictionary, false)
}

// NewContentReaderDictionaryOnDemand is NewContentReader that fetches
// dictionary entries only for the notes passed to LoadDictionary, for callers
// that read many notebooks but show dictionary meanings for few of their words.
func NewContentReaderDictionaryOnDemand(ctx context.Context, loader ContentLoader, dictionary DictionarySource) (*Reader, error) {
	r, err := newContentReader(ctx, loader, dictionary, false)
	if err != nil {
		return nil, err
	}
	r.content.dictionaryOnDemand = true
	return r, nil
}

// NewContentSummaryReader is a content Reader for views that only count words:
// it loads notebooks without their story line text (see OutlineLoader) and
// without dictionary entries, so a note's meaning is only what the notebook
// itself stores. Never build quiz cards or render pages from it.
func NewContentSummaryReader(ctx context.Context, loader ContentLoader) (*Reader, error) {
	return newContentReader(ctx, loader, nil, true)
}

func newContentReader(ctx context.Context, loader ContentLoader, dictionary DictionarySource, outline bool) (*Reader, error) {
	catalog, err := loader.Catalog(ctx)
	if err != nil {
		return nil, fmt.Errorf("read notebook catalog: %w", err)
	}
	dictionaryMap := make(map[string]rapidapi.Response)
	r := &Reader{
		indexes:          make(map[string]Index),
		flashcardIndexes: make(map[string]FlashcardIndex),
		etymologyIndexes: make(map[string]EtymologyIndex),
		grammarsMap:      make(map[string]map[string]map[int][]Correction),
		journalIDs:       make(map[string]struct{}),
		dictionaryMap:    dictionaryMap,
		definitionsMap:   make(DefinitionsMap),
		definitionsRaw:   make(map[string][]Definitions),
		definitionsDates: make(map[string]time.Time),
		content: &contentCache{
			ctx:        ctx,
			loader:     loader,
			dictionary: dictionary,
			outline:    outline,
			loaded:     make(map[string]*NotebookContent),
			words:      dictionaryMap,
		},
		definitionIDs:   make(map[string]bool),
		grammarIDs:      make(map[string]bool),
		definitionsDone: make(map[string]bool),
	}
	for _, e := range catalog {
		dir := e.Family + "/" + e.NotebookID
		switch e.Family {
		case FamilyStories, FamilyBooks, FamilyJournals:
			r.indexes[e.NotebookID] = Index{
				Path:          dir,
				IsBook:        e.Family == FamilyBooks,
				Kind:          e.Kind,
				ID:            e.NotebookID,
				Name:          e.Name,
				NotebookPaths: e.Paths,
			}
			if e.Family == FamilyJournals {
				r.journalIDs[e.NotebookID] = struct{}{}
			}
		case FamilyFlashcards:
			r.flashcardIndexes[e.NotebookID] = FlashcardIndex{
				ID:            e.NotebookID,
				Name:          e.Name,
				NotebookPaths: e.Paths,
				Path:          dir,
			}
		case FamilyEtymology:
			r.etymologyIndexes[e.NotebookID] = EtymologyIndex{
				ID:            e.NotebookID,
				Kind:          e.Kind,
				Name:          e.Name,
				NotebookPaths: e.Paths,
				Path:          dir,
				LatestDate:    e.LatestDate,
			}
		case FamilyDefinitions:
			r.definitionIDs[e.NotebookID] = true
		case FamilyGrammars:
			r.grammarIDs[e.NotebookID] = true
		}
	}
	for id := range r.etymologyIndexes {
		delete(r.indexes, id)
	}
	return r, nil
}

// Dictionary returns the dictionary entries for the words of the notebooks
// read so far (a directory Reader: the dictionary it was built with).
func (r *Reader) Dictionary() map[string]rapidapi.Response {
	return r.dictionaryMap
}

// Preload loads the given notebooks' content in one round of queries, so a
// caller about to read several notebooks does not load them one at a time.
// A directory Reader has everything on disk already.
func (r *Reader) Preload(ids ...string) error {
	if r.content == nil {
		return nil
	}
	return r.content.preload(ids)
}

// PreloadMatching loads, in one round of queries, every notebook in the
// catalog that keep accepts: for a caller about to read all of them.
func (r *Reader) PreloadMatching(keep func(notebookID string) bool) error {
	if r.content == nil {
		return nil
	}
	ids := make(map[string]bool)
	for id := range r.indexes {
		ids[id] = true
	}
	for id := range r.flashcardIndexes {
		ids[id] = true
	}
	for id := range r.etymologyIndexes {
		ids[id] = true
	}
	for id := range r.definitionIDs {
		ids[id] = true
	}
	for id := range r.grammarIDs {
		ids[id] = true
	}
	list := make([]string, 0, len(ids))
	for id := range ids {
		if keep(id) {
			list = append(list, id)
		}
	}
	return r.content.preload(list)
}

// ensureDefinitions loads a definitions book into the reader's definitions
// maps the first time it is needed (content Readers only; a directory Reader
// loads every book up front).
func (r *Reader) ensureDefinitions(bookID string) {
	if r.content == nil || !r.definitionIDs[bookID] {
		return
	}
	r.content.mu.Lock()
	done := r.definitionsDone[bookID]
	r.content.mu.Unlock()
	if done {
		return
	}
	nc, err := r.content.get(bookID)
	if err == nil {
		if fc := nc.Family(FamilyDefinitions); fc != nil {
			var defs []Definitions
			for _, f := range fc.Files {
				defs = append(defs, deepCopy(f.Definitions)...)
			}
			addDefinitions(r.withoutFlashcardWords(bookID, defs), bookID, r.definitionsMap, r.definitionsRaw, r.definitionsDates)
		}
	}
	r.content.mu.Lock()
	r.definitionsDone[bookID] = true
	r.content.mu.Unlock()
}

// PreloadEtymology loads every etymology notebook, and the notebooks reading
// them scans (see PreloadForOrigins), in one round of queries.
func (r *Reader) PreloadEtymology() error {
	ids := make([]string, 0, len(r.etymologyIndexes))
	for id := range r.etymologyIndexes {
		ids = append(ids, id)
	}
	return r.PreloadForOrigins(ids...)
}

// PreloadForOrigins loads ids together with every notebook
// ReadEtymologyNotebook scans for the scenes that use an origin (see
// originScanIDs), in one round of queries. Each load runs a query per content
// table, so a caller about to read etymology notebooks loads them in one round
// instead of one round each for the etymology, definitions and story
// notebooks.
func (r *Reader) PreloadForOrigins(ids ...string) error {
	return r.Preload(append(append([]string{}, ids...), r.originScanIDs()...)...)
}

// ensureAllDefinitions loads every definitions book.
func (r *Reader) ensureAllDefinitions() {
	if r.content == nil {
		return
	}
	ids := make([]string, 0, len(r.definitionIDs))
	for id := range r.definitionIDs {
		ids = append(ids, id)
	}
	_ = r.content.preload(ids)
	for _, id := range ids {
		r.ensureDefinitions(id)
	}
}

// ensureGrammars loads a story's grammar corrections the first time they are
// needed (content Readers only).
func (r *Reader) ensureGrammars(storyID string) {
	if r.content == nil || !r.grammarIDs[storyID] {
		return
	}
	r.content.mu.Lock()
	_, done := r.grammarsMap[storyID]
	r.content.mu.Unlock()
	if done {
		return
	}
	byTitle := make(map[string]map[int][]Correction)
	if nc, err := r.content.get(storyID); err == nil {
		if fc := nc.Family(FamilyGrammars); fc != nil {
			for _, f := range fc.Files {
				addGrammarEntries(byTitle, deepCopy(f.Grammar))
			}
		}
	}
	ensureUniqueCorrectionIDs(storyID, byTitle)
	r.content.mu.Lock()
	r.grammarsMap[storyID] = byTitle
	r.content.mu.Unlock()
}

// MemoryContent is an in-memory ContentLoader over parsed notebooks.
type MemoryContent struct {
	notebooks []NotebookContent
}

// NewMemoryContent returns a loader serving the given notebooks.
func NewMemoryContent(notebooks []NotebookContent) *MemoryContent {
	return &MemoryContent{notebooks: notebooks}
}

// Catalog implements ContentLoader.
func (m *MemoryContent) Catalog(_ context.Context) ([]CatalogEntry, error) {
	var out []CatalogEntry
	for _, nc := range m.notebooks {
		out = append(out, catalogOf(nc)...)
	}
	return out, nil
}

// Load implements ContentLoader.
func (m *MemoryContent) Load(_ context.Context, ids []string) ([]NotebookContent, error) {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var out []NotebookContent
	for _, nc := range m.notebooks {
		if want[nc.ID] {
			out = append(out, nc)
		}
	}
	return out, nil
}

// catalogOf returns the catalog rows describing nc.
func catalogOf(nc NotebookContent) []CatalogEntry {
	out := make([]CatalogEntry, 0, len(nc.Families))
	for _, fc := range nc.Families {
		e := CatalogEntry{NotebookID: nc.ID, Family: fc.Family, Kind: fc.Kind, Name: fc.Name}
		for _, f := range fc.Files {
			e.Paths = append(e.Paths, f.Path)
			if d := f.sessionDate(); d.After(e.LatestDate) {
				e.LatestDate = d
			}
		}
		out = append(out, e)
	}
	return out
}

// sessionDate is an etymology file's date: the first dated entry of a new-shape
// file, or a legacy file's date (zero for other shapes).
func (f ContentFile) sessionDate() time.Time {
	for _, entry := range f.Etymology {
		if !entry.Date.IsZero() {
			return entry.Date
		}
	}
	if f.EtymologyLegacy != nil {
		return f.EtymologyLegacy.Date
	}
	return time.Time{}
}

// MapDictionary is a DictionarySource over an in-memory dictionary.
type MapDictionary map[string]rapidapi.Response

// Responses implements DictionarySource.
func (m MapDictionary) Responses(_ context.Context, words []string) (map[string]rapidapi.Response, error) {
	out := make(map[string]rapidapi.Response)
	for _, w := range words {
		if resp, ok := m[w]; ok {
			out[w] = resp
		}
	}
	return out, nil
}

// SourceResolver returns the resolver for notebookID's content references,
// over the sources the given families declare, tried in that order. Pass the
// family the content being shown was read from (plus, for a story, the
// definitions family merged into its scenes). A directory Reader, a notebook
// that can't be loaded and a family without sources resolve nothing.
func (r *Reader) SourceResolver(notebookID string, families ...string) SourceResolver {
	nc := r.loadedContent(notebookID)
	if nc == nil {
		return SourceResolver{}
	}
	var declared [][]NotebookSource
	for _, family := range families {
		if fc := nc.Family(family); fc != nil && len(fc.Sources) > 0 {
			declared = append(declared, fc.Sources)
		}
	}
	return NewSourceResolver(declared...)
}

// NotebookLicense is what a notebook's attribution footer shows: the license
// of the notebook as a whole and every source it declares.
type NotebookLicense struct {
	License    string
	LicenseURL string
	Sources    []NotebookSource
}

// NotebookLicense returns notebookID's license and sources. The license is the
// first one declared, trying the given families first and then the others in
// family order; the sources are every family's, in the same order, a source
// two families declare alike (same id, name and url) listed once. Empty for a
// directory Reader or a notebook without either.
func (r *Reader) NotebookLicense(notebookID string, families ...string) NotebookLicense {
	nc := r.loadedContent(notebookID)
	if nc == nil {
		return NotebookLicense{}
	}
	order := append([]string{}, families...)
	for _, f := range Families {
		if !containsString(order, f) {
			order = append(order, f)
		}
	}
	var out NotebookLicense
	type sourceKey struct{ id, name, url string }
	listed := make(map[sourceKey]bool)
	for _, family := range order {
		fc := nc.Family(family)
		if fc == nil {
			continue
		}
		if out.License == "" && out.LicenseURL == "" {
			out.License, out.LicenseURL = fc.License, fc.LicenseURL
		}
		for _, s := range fc.Sources {
			key := sourceKey{s.ID, s.Name, s.URL}
			if listed[key] {
				continue
			}
			listed[key] = true
			out.Sources = append(out.Sources, s)
		}
	}
	return out
}

// loadedContent returns notebookID's content for a content Reader, or nil.
func (r *Reader) loadedContent(notebookID string) *NotebookContent {
	if r == nil || r.content == nil {
		return nil
	}
	nc, err := r.content.get(notebookID)
	if err != nil {
		return nil
	}
	return nc
}
