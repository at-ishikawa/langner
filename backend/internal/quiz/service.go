package quiz

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// Service owns all quiz business logic shared between the CLI and RPC handler.
type Service struct {
	notebooksConfig config.NotebooksConfig
	// clientResolver resolves the inference client PER REQUEST from the
	// signed-in user's credentials, replacing the old boot-time singleton: each
	// grade call passes its userID and grades with that user's own provider +
	// API key. In mock mode (e2e) and the single-user CLI it is a static
	// resolver returning one fixed client.
	clientResolver     inference.ClientResolver
	dictionaryMap      map[string]rapidapi.Response
	learningRepository learning.LearningRepository
	// historyStore, when set, is the READ side for learning history: the
	// runtime reads every word's success/failure log from the database
	// through this seam instead of re-parsing the YAML files under
	// learning_notes/. It returns the SAME map[notebookID][]LearningHistory
	// shape notebook.NewLearningHistories produced, so every downstream
	// filter/validator is unchanged. Nil in YAML-only mode (no DB
	// configured), in which case loadHistories falls back to the YAML
	// reader. Both the write repos (learningRepository) and this read store
	// resolve a log's canonical storage key with the same rule, keeping the
	// read symmetric with the write (learning-history invariant L2).
	historyStore learning.HistoryStore
	// intervals picks the review schedule each user's answers are scheduled
	// with (their own setting, else the quiz config default). Every interval
	// this service computes for a user goes through intervals.CalculatorFor.
	intervals      *learning.IntervalSchedules
	disableShuffle bool
	// skipFlagRepo, when set (DB mode), routes the deliberate Exclude action
	// (SkipWord/ResumeWord) to the DB skip-flag tables instead of writing the
	// on-disk learning_notes YAML — completing the DB-only-writes cutover for
	// the exclude marker. noteRepo/originRepo resolve an expression to the
	// note_id/origin_id the read side keys skip flags under (learning-history
	// invariant L2). All three are nil in YAML-only mode, where SkipWord/
	// ResumeWord keep writing the on-disk YAML.
	skipFlagRepo notebook.SkipFlagRepository
	noteRepo     notebook.NoteRepository
	originRepo   notebook.EtymologyOriginRepository
	// aclRepo, when set (DB mode), resolves notebook public/private visibility
	// (auth Phase 3). Every read path that lists or loads a notebook consults
	// its predicate so a private notebook never leaks to a non-owner: the
	// scoped history reads are filtered by visibility, and the reader-driven
	// listing loaders (LoadNotebookSummaries / LoadAllWords / grammar summaries)
	// and the by-id loaders (LoadCards / LoadReverseCards / grammar posts) gate
	// each notebook id. Nil in YAML-only / no-DB dev, where every notebook is
	// visible.
	aclRepo notebook.NotebookVisibility
	// content, when set, is where notebooks are read from: the Postgres
	// content tables on the server. Nil only for the local CLI quiz, which
	// reads the learner's own notebook directories from notebooksConfig.
	content notebook.ContentLoader
	// dictionary resolves dictionary-backed words of the notebooks content
	// readers load (the server's dictionary_entries).
	dictionary notebook.DictionarySource
	// userDefsRepo, when set (DB mode), is the per-user private registration
	// store. The story card/reverse-card loaders overlay the requesting user's
	// registered highlights onto the shared book's scenes so a registered word
	// becomes THAT user's Standard/Reverse card — privately, never leaking to
	// other readers of a shared book. Nil in YAML-only / no-DB dev.
	userDefsRepo *notebook.UserDefinitionsRepository
	// rootFamilyRepo, when set (DB mode), stores the Root Family quiz's
	// per-family series and exclusions. Nil without a database.
	rootFamilyRepo learning.RootFamilyRepository
	// answerGrades, when set (DB mode), records each graded answer of the
	// normal quizzes next to its attempt (answer_grade.go). Nil without a
	// database.
	answerGrades learning.AnswerGradeRepository
}

// NewService creates a new Service.
// learningRepo is optional; pass nil when DB is not configured.
// clientResolver resolves the per-user inference client for grading; pass an
// inference.StaticResolver for the single-client CLI / mock-grader paths.
func NewService(notebooksConfig config.NotebooksConfig, clientResolver inference.ClientResolver, dictionaryMap map[string]rapidapi.Response, learningRepo learning.LearningRepository, quizCfg config.QuizConfig) *Service {
	return &Service{
		notebooksConfig:    notebooksConfig,
		clientResolver:     clientResolver,
		dictionaryMap:      dictionaryMap,
		learningRepository: learningRepo,
		intervals:          learning.NewIntervalSchedules(nil, quizCfg),
		disableShuffle:     quizCfg.DisableShuffle,
	}
}

// SetHistoryStore installs the DB-backed learning-history read store.
// Called from bootstrap once the database is connected; when it is nil
// (YAML-only mode) loadHistories reads the on-disk learning_notes YAML.
func (s *Service) SetHistoryStore(store learning.HistoryStore) {
	s.historyStore = store
}

// SetIntervalSchedules installs the per-user review schedules (DB mode).
// Without it every user's answers are scheduled with the quiz config default.
func (s *Service) SetIntervalSchedules(intervals *learning.IntervalSchedules) {
	s.intervals = intervals
}

// IntervalSchedules returns the per-user review schedules the service
// schedules answers with.
func (s *Service) IntervalSchedules() *learning.IntervalSchedules {
	return s.intervals
}

// SetSkipStores installs the DB skip-flag repository plus the note/origin
// repositories SkipWord/ResumeWord use to resolve an expression to its DB
// note_id/origin_id. Called from bootstrap once the database is connected;
// when skipFlagRepo is nil (YAML-only mode) SkipWord/ResumeWord write the
// on-disk learning_notes YAML as before.
func (s *Service) SetSkipStores(skipFlagRepo notebook.SkipFlagRepository, noteRepo notebook.NoteRepository, originRepo notebook.EtymologyOriginRepository) {
	s.skipFlagRepo = skipFlagRepo
	s.noteRepo = noteRepo
	s.originRepo = originRepo
}

// SetNotebookACL installs the notebook visibility resolver (auth Phase 3).
// Called from bootstrap once the database is connected; nil (YAML-only / no-DB
// dev) means every notebook is visible.
func (s *Service) SetNotebookACL(aclRepo notebook.NotebookVisibility) {
	s.aclRepo = aclRepo
}

// SetContent installs where notebooks are read from (the Postgres content
// tables on the server) and the stored dictionary their words resolve
// through. Without it the Service reads the configured local
// notebook directories, which only the CLI does.
func (s *Service) SetContent(content notebook.ContentLoader, dictionary notebook.DictionarySource) {
	s.content = content
	s.dictionary = dictionary
}

// SetUserDefinitionsRepo installs the per-user private registration store so
// the card loaders overlay a user's registered highlights onto shared books.
// Called from bootstrap once the database is connected; nil (YAML-only / no-DB
// dev) means no overlay (registrations surface only through content defs).
func (s *Service) SetUserDefinitionsRepo(repo *notebook.UserDefinitionsRepository) {
	s.userDefsRepo = repo
}

// readStoryNotebooksOverlaid reads a story/book's notebooks and merges the
// requesting user's PRIVATE registered highlights onto them (additive), so the
// quiz builds that user's cards from both content-declared and registered
// words. No-op overlay when the per-user store isn't configured or the user
// isn't signed in. This is the quiz side of the notes→content bridge (the
// reader side lives in server.NotebookHandler).
func (s *Service) readStoryNotebooksOverlaid(reader *notebook.Reader, userID int64, notebookID string) ([]notebook.StoryNotebook, error) {
	return s.overlaidStories(reader, s.userDefinitions(userID, notebookID), notebookID)
}

// userDefinitions reads the user's registered highlights for notebookIDs in
// one query, keyed by notebook id; nil when there is no user or repository, or
// the read failed (the overlay is best-effort).
func (s *Service) userDefinitions(userID int64, notebookIDs ...string) map[string][]notebook.UserDefinition {
	if s.userDefsRepo == nil || userID <= 0 {
		return nil
	}
	defs, err := s.userDefsRepo.ListForUserNotebooks(context.Background(), userID, notebookIDs)
	if err != nil {
		slog.Warn("load user definitions overlay failed (quiz)", "notebooks", notebookIDs, "error", err)
		return nil
	}
	return defs
}

// overlaidStories is readStoryNotebooksOverlaid with the highlights already
// read (userDefinitions).
func (s *Service) overlaidStories(reader *notebook.Reader, defs map[string][]notebook.UserDefinition, notebookID string) ([]notebook.StoryNotebook, error) {
	stories, paths, err := reader.ReadStoryNotebooksWithPaths(notebookID)
	if err != nil {
		return nil, err
	}
	if defs == nil {
		return stories, nil
	}
	return notebook.ApplyUserDefinitionsOverlay(notebookID, stories, paths, defs[notebookID]), nil
}

// visibleNotebooks returns a predicate reporting whether a notebook is visible
// to userID. When no ACL repository is installed (YAML-only / no-DB dev) every
// notebook is visible. It is the ONE place the read paths obtain the filter, so
// listing loaders and by-id loaders enforce visibility identically.
func (s *Service) visibleNotebooks(userID int64) (notebook.VisibilityPredicate, error) {
	if s.aclRepo == nil {
		return notebook.AllVisible, nil
	}
	return s.aclRepo.VisibleNotebookIDs(context.Background(), userID)
}

// loadHistoriesForNotebooks returns histories for ONLY the given notebooks. It
// is the scoped read the quiz load / submit paths use so a single-notebook quiz
// (or a per-card grade) doesn't ship the entire learning history over the wire
// every request — the fix for the DB egress blowout. In DB mode it pushes the
// scope into SQL (HistoryStore.LoadForNotebooks); in YAML mode it loads then
// filters (the YAML reader is local, so there's no egress there to save).
//
// The result is also filtered by notebook VISIBILITY (auth Phase 3): a notebook
// the user may not see is dropped, so every count/status/relearn read that keys
// off the history map inherits the enforcement. The listing/by-id loaders gate
// each id with visibleNotebooks too (a private notebook has on-disk content
// regardless of history).
// userID scopes the read to one account's learning history (auth Phase 2). It
// is threaded as a PARAMETER from the connect handler (which reads it from the
// request context via auth.UserIDFromContext), never stored on the shared
// Service. In YAML-only mode the on-disk reader is single-tenant and ignores
// userID.
func (s *Service) loadHistoriesForNotebooks(userID int64, notebookIDs ...string) (map[string][]notebook.LearningHistory, error) {
	var load func(context.Context, []string, int64) (map[string][]notebook.LearningHistory, error)
	if s.historyStore != nil {
		load = s.historyStore.LoadForNotebooks
	}
	return s.loadScopedHistories(load, userID, notebookIDs)
}

// loadSummaryHistoriesForNotebooks is loadHistoriesForNotebooks for count-only
// views: when the store supports it, it reads only the logs review scheduling
// uses (see learning.DBHistoryStore.LoadSummaryForNotebooks), so the quiz
// options summary doesn't download the learner's entire history.
func (s *Service) loadSummaryHistoriesForNotebooks(userID int64, notebookIDs ...string) (map[string][]notebook.LearningHistory, error) {
	if st, ok := s.historyStore.(interface {
		LoadSummaryForNotebooks(context.Context, []string, int64) (map[string][]notebook.LearningHistory, error)
	}); ok {
		return s.loadScopedHistories(st.LoadSummaryForNotebooks, userID, notebookIDs)
	}
	return s.loadHistoriesForNotebooks(userID, notebookIDs...)
}

// loadSkipStateForNotebooks is loadHistoriesForNotebooks for callers that only
// ask whether a word is excluded from a quiz: when the store supports it, no
// learning logs are read (see learning.DBHistoryStore.LoadSkipStateForNotebooks).
func (s *Service) loadSkipStateForNotebooks(userID int64, notebookIDs ...string) (map[string][]notebook.LearningHistory, error) {
	if st, ok := s.historyStore.(interface {
		LoadSkipStateForNotebooks(context.Context, []string, int64) (map[string][]notebook.LearningHistory, error)
	}); ok {
		return s.loadScopedHistories(st.LoadSkipStateForNotebooks, userID, notebookIDs)
	}
	return s.loadHistoriesForNotebooks(userID, notebookIDs...)
}

// loadScopedHistories reads notebookIDs' histories with load (nil = the YAML
// files) and filters them by notebook visibility.
func (s *Service) loadScopedHistories(load func(context.Context, []string, int64) (map[string][]notebook.LearningHistory, error), userID int64, notebookIDs []string) (map[string][]notebook.LearningHistory, error) {
	var histories map[string][]notebook.LearningHistory
	var err error
	if load != nil {
		histories, err = load(context.Background(), notebookIDs, userID)
		if err != nil {
			return nil, err
		}
	} else {
		all, aerr := notebook.NewLearningHistories(s.notebooksConfig.LearningNotesDirectory)
		if aerr != nil {
			return nil, aerr
		}
		histories = make(map[string][]notebook.LearningHistory, len(notebookIDs))
		for _, id := range notebookIDs {
			if h, ok := all[id]; ok {
				histories[id] = h
			}
		}
	}
	visible, err := s.visibleNotebooks(userID)
	if err != nil {
		return nil, fmt.Errorf("resolve notebook visibility: %w", err)
	}
	return notebook.FilterHistoriesByVisibility(histories, visible), nil
}

// loadHistoriesForDateRange returns histories built from ONLY the logs whose
// learned_at falls in [from, to) (plus the notes/origins/corrections those logs
// reference). It is the scoped read the Relearn pool uses: Relearn only cares
// about misses inside its recent-miss window, so a session doesn't ship the
// entire learning history over the wire on every start. A zero from/to means
// unbounded on that end. In DB mode it pushes the window into SQL
// (HistoryStore.LoadForDateRange); in YAML mode it loads the local files then
// filters by date, so the map shape is identical either way.
// userID scopes the read to one account's learning history (auth Phase 2), and
// the result is filtered by notebook VISIBILITY (auth Phase 3), see
// loadHistoriesForNotebooks.
func (s *Service) loadHistoriesForDateRange(userID int64, from, to time.Time) (map[string][]notebook.LearningHistory, error) {
	var histories map[string][]notebook.LearningHistory
	var err error
	if s.historyStore != nil {
		histories, err = s.historyStore.LoadForDateRange(context.Background(), from, to, userID)
	} else {
		// YAML mode is local (no egress to save), and the sole caller re-filters
		// by its window, so return the on-disk histories unchanged — same as the
		// YAML branch of loadHistoriesForNotebooks.
		histories, err = notebook.NewLearningHistories(s.notebooksConfig.LearningNotesDirectory)
	}
	if err != nil {
		return nil, err
	}
	visible, err := s.visibleNotebooks(userID)
	if err != nil {
		return nil, fmt.Errorf("resolve notebook visibility: %w", err)
	}
	return notebook.FilterHistoriesByVisibility(histories, visible), nil
}

// preloadHistoriesKey types the context value carrying a batch's pre-loaded
// histories. Unexported so only WithPreloadedHistories can set it.
type preloadHistoriesKey struct{}

// WithPreloadedHistories returns a context carrying histories keyed by notebook
// ID for nextIntervalDays to reuse, so a batch submit reads each notebook's
// history ONCE (before the loop) instead of once per graded card. It is
// request-scoped — the map lives on this one call's context, never on the
// shared Service — so it is safe when the process serves multiple users.
func WithPreloadedHistories(ctx context.Context, histories map[string][]notebook.LearningHistory) context.Context {
	return context.WithValue(ctx, preloadHistoriesKey{}, histories)
}

// preloadedHistories returns the batch preload installed by
// WithPreloadedHistories, or nil when none is present.
func preloadedHistories(ctx context.Context) map[string][]notebook.LearningHistory {
	m, _ := ctx.Value(preloadHistoriesKey{}).(map[string][]notebook.LearningHistory)
	return m
}

// PreloadHistoriesForNotebooks loads the given notebooks' histories in one
// scoped read, for a batch handler to install via WithPreloadedHistories before
// grading a batch. Best-effort: an error yields an empty map so callers just
// fall back to the per-card scoped read.
func (s *Service) PreloadHistoriesForNotebooks(userID int64, notebookIDs ...string) map[string][]notebook.LearningHistory {
	m, err := s.loadHistoriesForNotebooks(userID, notebookIDs...)
	if err != nil {
		return map[string][]notebook.LearningHistory{}
	}
	return m
}

func (s *Service) newReader() (*notebook.Reader, error) {
	if s.content != nil {
		// Only story and flashcard cards show dictionary meanings: their loaders
		// fetch the entries of the notebook they quiz (Reader.LoadDictionary).
		return notebook.NewContentReaderDictionaryOnDemand(context.Background(), s.content, s.dictionary)
	}
	dirs := notebook.ContentDirs{
		Stories:     s.notebooksConfig.StoriesDirectories,
		Flashcards:  s.notebooksConfig.FlashcardsDirectories,
		Books:       s.notebooksConfig.BooksDirectories,
		Definitions: s.notebooksConfig.DefinitionsDirectories,
		Etymology:   s.notebooksConfig.EtymologyDirectories,
		Journals:    s.notebooksConfig.JournalsDirectories,
		Grammars:    s.notebooksConfig.GrammarsDirectories,
	}
	reader, err := notebook.NewReader(
		dirs.Stories,
		dirs.Flashcards,
		dirs.Books,
		dirs.Definitions,
		dirs.Etymology,
		s.dictionaryMap,
	)
	if err != nil {
		return nil, err
	}
	// Journals are stored in the story format but kept in their own directory;
	// register them so the grammar quiz can read them and IsJournal can tag
	// them apart from plain vocabulary stories.
	if err := reader.LoadJournals(dirs.Journals); err != nil {
		return nil, fmt.Errorf("reader.LoadJournals() > %w", err)
	}
	if err := reader.LoadGrammars(dirs.Grammars); err != nil {
		return nil, fmt.Errorf("reader.LoadGrammars() > %w", err)
	}
	return reader, nil
}

// newSummaryReader is newReader for count-only views: on stored content it
// skips story line text and dictionary entries (notebook.NewContentSummaryReader).
func (s *Service) newSummaryReader() (*notebook.Reader, error) {
	if s.content != nil {
		return notebook.NewContentSummaryReader(context.Background(), s.content)
	}
	return s.newReader()
}

// NewReader creates a new notebook reader. Exported for use by handlers
// that need to pass a reader to multiple service methods.
func (s *Service) NewReader() (*notebook.Reader, error) {
	return s.newReader()
}

// LoadNotebookSummaries returns all available notebooks with their review counts.
//
// includeUnstudied, when true, makes ReviewCount and ReverseReviewCount
// (per notebook and per section) reflect what the actual quiz will load
// when "Include unstudied words" is on — never-seen words AND words
// still within their SR interval. When false (default), counts are
// due-only, matching the conservative default the quiz uses without
// the toggle.
func (s *Service) LoadNotebookSummaries(userID int64, includeUnstudied bool) ([]NotebookSummary, error) {
	reader, err := s.newSummaryReader()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize notebook reader: %w", err)
	}

	// Scope the history read to exactly the notebooks this summary walks (every
	// story + flashcard index, plus the definitions-only books below) instead of
	// loading the whole dataset. The counts only index learningHistories[id] for
	// these ids, so a scoped read is identical output with far less egress — and
	// it carries no unbounded query. (Etymology notebooks need no history: their
	// summary is just an origin count.)
	summaryIDSet := make(map[string]struct{})
	for id := range reader.GetStoryIndexes() {
		summaryIDSet[id] = struct{}{}
	}
	for id := range reader.GetFlashcardIndexes() {
		summaryIDSet[id] = struct{}{}
	}
	for _, id := range reader.GetDefinitionsBookIDs() {
		summaryIDSet[id] = struct{}{}
	}
	summaryIDs := make([]string, 0, len(summaryIDSet))
	for id := range summaryIDSet {
		summaryIDs = append(summaryIDs, id)
	}
	learningHistories, err := s.loadSummaryHistoriesForNotebooks(userID, summaryIDs...)
	if err != nil {
		return nil, fmt.Errorf("failed to load learning histories: %w", err)
	}

	// Notebook visibility (auth Phase 3): the reader enumerates every notebook
	// on disk, so a private notebook the user doesn't own must be skipped here
	// or it would appear in the quiz options list with empty (filtered) counts.
	visible, err := s.visibleNotebooks(userID)
	if err != nil {
		return nil, fmt.Errorf("resolve notebook visibility: %w", err)
	}
	// The summary reads every notebook the user can see: load them together.
	if err := reader.PreloadMatching(visible); err != nil {
		return nil, err
	}

	var summaries []NotebookSummary

	var storyIDs []string
	for id := range reader.GetStoryIndexes() {
		if visible(id) {
			storyIDs = append(storyIDs, id)
		}
	}
	userDefs := s.userDefinitions(userID, storyIDs...)
	for id, index := range reader.GetStoryIndexes() {
		if !visible(id) {
			continue
		}
		// Overlay the user's private registered highlights so a shared book whose
		// ONLY words are the ones this user saved still shows up in the quiz hub
		// with a word/review count (otherwise an imported book with no authored
		// definitions counts as 0 words and is filtered out of the list).
		stories, err := s.overlaidStories(reader, userDefs, id)
		if err != nil {
			return nil, fmt.Errorf("failed to read story notebook %q: %w", id, err)
		}

		filtered, err := notebook.FilterStoryNotebooks(
			stories, learningHistories[id], reader.Dictionary(),
			false, includeUnstudied, true, false, notebook.QuizTypeNotebook,
			false, // summary needs the due COUNT only — don't resolve meanings
		)
		if err != nil {
			return nil, fmt.Errorf("failed to filter story notebook %q: %w", id, err)
		}

		var latestDate time.Time
		for _, s := range stories {
			if s.Date.After(latestDate) {
				latestDate = s.Date
			}
		}
		standardKeys := storyDefinitionKeys(filtered)
		reverseKeys := reverseStoryDefinitionKeys(stories, learningHistories[id], includeUnstudied)
		etymCount := countStoryEtymologyDefinitions(stories)
		// Journals are surfaced under a dedicated "Journal" kind so the
		// frontend can list them in a Journals tab and exclude them from the
		// Vocabulary tab (which keeps every non-Etymology kind). The same
		// notebook still appears as a separate "Grammar" summary via
		// LoadGrammarStorySummaries for the grammar quiz tab.
		kind := kindFromIndex(index)
		if reader.IsJournal(id) {
			kind = "Journal"
		}
		summaries = append(summaries, NotebookSummary{
			NotebookID:           id,
			Name:                 index.Name,
			ReviewCount:          len(standardKeys),
			ReverseReviewCount:   len(reverseKeys),
			CombinedReviewCount:  countUnion(standardKeys, reverseKeys),
			SentenceReviewCounts: sentenceReviewCounts(storySentenceKeys(stories, learningHistories[id]), standardKeys, reverseKeys),
			EtymologyReviewCount: etymCount,
			VocabularyCount:      countStoryDefinitions(stories),
			LatestDate:           latestDate,
			Kind:                 kind,
			HasContent:           storyHasContent(stories),
			Sections:             storySectionSummaries(stories, filtered, learningHistories[id], includeUnstudied),
		})
	}

	for id, index := range reader.GetFlashcardIndexes() {
		if !visible(id) {
			continue
		}
		notebooks, err := reader.ReadFlashcardNotebooks(id)
		if err != nil {
			return nil, fmt.Errorf("failed to read flashcard notebook %q: %w", id, err)
		}

		// Summary counts pass `includeUnstudied` through to the filter so
		// the "due" number on the quiz start page matches what the
		// standard quiz will load when the user has the "Include
		// unstudied words" toggle on. The frontend re-fetches with
		// includeUnstudied=true when the toggle flips.
		filtered, err := notebook.FilterFlashcardNotebooks(
			notebooks, learningHistories[id], reader.Dictionary(), false, includeUnstudied, notebook.QuizTypeNotebook,
			false, // summary needs the due COUNT only — don't resolve meanings
		)
		if err != nil {
			return nil, fmt.Errorf("failed to filter flashcard notebook %q: %w", id, err)
		}

		standardKeys := flashcardCardKeys(filtered)
		reverseKeys := reverseFlashcardCardKeys(notebooks, learningHistories[id], includeUnstudied)
		etymCount := countFlashcardEtymologyCards(notebooks)
		var latestDate time.Time
		for _, n := range notebooks {
			if n.Date.After(latestDate) {
				latestDate = n.Date
			}
		}
		summaries = append(summaries, NotebookSummary{
			NotebookID:           id,
			Name:                 index.Name,
			ReviewCount:          len(standardKeys),
			ReverseReviewCount:   len(reverseKeys),
			CombinedReviewCount:  countUnion(standardKeys, reverseKeys),
			SentenceReviewCounts: sentenceReviewCounts(flashcardSentenceKeys(notebooks, learningHistories[id]), standardKeys, reverseKeys),
			EtymologyReviewCount: etymCount,
			VocabularyCount:      countFlashcardCards(notebooks),
			LatestDate:           latestDate,
			Sections:             flashcardSectionSummaries(notebooks, filtered, learningHistories[id], includeUnstudied),
		})
	}

	// Add definitions-only books (not already in story or flashcard indexes)
	storyIndexes := reader.GetStoryIndexes()
	flashcardIndexes := reader.GetFlashcardIndexes()
	for _, nbID := range reader.GetDefinitionsBookIDs() {
		if !visible(nbID) {
			continue
		}
		if _, isStory := storyIndexes[nbID]; isStory {
			continue
		}
		defs, ok := reader.GetDefinitionsNotesByTitle(nbID)
		if !ok {
			continue
		}
		conceptHeads := definitionConceptHeads(reader, nbID)
		order := reader.GetDefinitionsSessionOrder(nbID)
		standardKeys := definitionNoteKeys(defs, learningHistories[nbID], false, includeUnstudied, conceptHeads)
		reverseKeys := definitionNoteKeys(defs, learningHistories[nbID], true, includeUnstudied, conceptHeads)
		vocabularyCount := countDefinitionEntries(defs, conceptHeads)
		// Only skip genuinely-empty books. A fully-studied book (nothing due
		// right now) MUST still be listed — story/flashcard notebooks list
		// unconditionally, so definitions books must too, or a learner's own
		// finished notebook silently disappears from the Learn/quiz list.
		if vocabularyCount == 0 {
			continue
		}
		summary := NotebookSummary{
			NotebookID: nbID,
			// A definitions book's index.yml carries no name in the reader, so
			// resolve it from a sibling family index (a composite notebook shares
			// its id across families and its name often lives on the etymology/
			// story side); fall back to the id only when no name exists anywhere.
			Name:                 notebookDisplayName(reader, nbID),
			ReviewCount:          len(standardKeys),
			ReverseReviewCount:   len(reverseKeys),
			CombinedReviewCount:  countUnion(standardKeys, reverseKeys),
			SentenceReviewCounts: sentenceReviewCounts(definitionSentenceKeys(defs, learningHistories[nbID], conceptHeads), standardKeys, reverseKeys),
			VocabularyCount:      vocabularyCount,
			Kind:                 "Books",
			LatestDate:           reader.GetDefinitionsLatestDate(nbID),
			Sections:             definitionsSectionSummaries(defs, order, learningHistories[nbID], includeUnstudied, conceptHeads),
		}
		// A composite notebook's definitions family counts toward its flashcard
		// notebook's row: one notebook, one row.
		if _, isFlashcard := flashcardIndexes[nbID]; isFlashcard {
			if i := slices.IndexFunc(summaries, func(s NotebookSummary) bool { return s.NotebookID == nbID }); i >= 0 {
				mergeNotebookSummary(&summaries[i], summary)
				continue
			}
		}
		summaries = append(summaries, summary)
	}

	// Add etymology notebooks so they stay browsable from the Learn hub's
	// Etymology tab. The standalone etymology-origin quiz was removed (etymology
	// words are quizzed as ordinary vocabulary), so there is no per-word due
	// schedule to compute here — the summary just lists each etymology notebook
	// with its origin count so a learner can still open and read it.
	for id, index := range reader.GetEtymologyIndexes() {
		if !visible(id) {
			continue
		}
		origins, err := reader.ReadEtymologyNotebook(id)
		if err != nil {
			continue
		}
		summaries = append(summaries, NotebookSummary{
			NotebookID:           id,
			Name:                 index.Name,
			EtymologyReviewCount: len(origins),
			Kind:                 "Etymology",
			LatestDate:           index.LatestDate,
		})
	}

	// Add stories that have grammar annotations (grammar quiz)
	grammarSummaries, err := s.grammarStorySummaries(reader, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to load grammar story summaries: %w", err)
	}
	summaries = append(summaries, grammarSummaries...)

	return summaries, nil
}

// mergeNotebookSummary adds a composite notebook's definitions-family summary
// to its flashcards-family one. The families share no word (see
// notebook.Reader's withoutFlashcardWords), so their counts add up.
func mergeNotebookSummary(dst *NotebookSummary, src NotebookSummary) {
	dst.ReviewCount += src.ReviewCount
	dst.ReverseReviewCount += src.ReverseReviewCount
	dst.CombinedReviewCount += src.CombinedReviewCount
	dst.SentenceReviewCounts.Due += src.SentenceReviewCounts.Due
	dst.SentenceReviewCounts.WithoutStandard += src.SentenceReviewCounts.WithoutStandard
	dst.SentenceReviewCounts.WithoutReverse += src.SentenceReviewCounts.WithoutReverse
	dst.SentenceReviewCounts.WithoutBoth += src.SentenceReviewCounts.WithoutBoth
	dst.VocabularyCount += src.VocabularyCount
	if src.LatestDate.After(dst.LatestDate) {
		dst.LatestDate = src.LatestDate
	}
	dst.Sections = append(dst.Sections, src.Sections...)
}

// notebookDisplayName resolves the human name for a notebook id. Definitions
// books don't retain a name in the reader, so for a composite notebook (one id
// shared across families) the name typically lives on a sibling family index
// (etymology / story / flashcard). Falls back to the id when no family carries a
// name — matching the pre-existing behavior for a nameless definitions-only book.
func notebookDisplayName(reader *notebook.Reader, id string) string {
	if idx, ok := reader.GetStoryIndexes()[id]; ok && strings.TrimSpace(idx.Name) != "" {
		return idx.Name
	}
	if idx, ok := reader.GetFlashcardIndexes()[id]; ok && strings.TrimSpace(idx.Name) != "" {
		return idx.Name
	}
	if idx, ok := reader.GetEtymologyIndexes()[id]; ok && strings.TrimSpace(idx.Name) != "" {
		return idx.Name
	}
	return id
}

// buildOriginMap builds a map of origin|language -> EtymologyOrigin from all etymology notebooks.
// visibleIDs returns the ids visible accepts.
func visibleIDs(ids []string, visible notebook.VisibilityPredicate) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if visible(id) {
			out = append(out, id)
		}
	}
	return out
}

func buildOriginMap(reader *notebook.Reader) map[string]notebook.EtymologyOrigin {
	originMap := make(map[string]notebook.EtymologyOrigin)
	if err := reader.PreloadEtymology(); err != nil {
		slog.Warn("load etymology notebooks failed", "error", err)
	}
	// Sorted so an origin declared by two notebooks resolves the same way on
	// every request (the later notebook id wins).
	ids := make([]string, 0, len(reader.GetEtymologyIndexes()))
	for id := range reader.GetEtymologyIndexes() {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		origins, err := reader.ReadEtymologyNotebook(id)
		if err != nil {
			continue
		}
		for _, o := range withOriginSources(reader, id, origins) {
			key := strings.ToLower(o.Origin + "|" + o.Language)
			originMap[key] = o
		}
	}
	return originMap
}

// withOriginSources returns a copy of an etymology notebook's origins with
// each one's sources resolved against that notebook's etymology family, so
// feedback can say where an origin's meaning / note came from.
func withOriginSources(reader *notebook.Reader, etymologyID string, origins []notebook.EtymologyOrigin) []notebook.EtymologyOrigin {
	sources := reader.SourceResolver(etymologyID, notebook.FamilyEtymology)
	out := make([]notebook.EtymologyOrigin, len(origins))
	for i, o := range origins {
		o.FieldAttributions = sources.ResolveFields(o.Sources)
		out[i] = o
	}
	return out
}

// resolveOriginParts resolves OriginPartRef references to full WordOriginPart data.
func resolveOriginParts(refs []notebook.OriginPartRef, originMap map[string]notebook.EtymologyOrigin) []WordOriginPart {
	if len(refs) == 0 || len(originMap) == 0 {
		return nil
	}
	var parts []WordOriginPart
	for _, ref := range refs {
		key := strings.ToLower(ref.Origin + "|" + ref.Language)
		if o, ok := originMap[key]; ok {
			parts = append(parts, WordOriginPart{Origin: o.Origin, Type: o.Type, Language: o.Language, Meaning: o.Meaning, FieldSources: o.FieldAttributions})
		} else {
			// Try matching by origin only
			for k, o := range originMap {
				if strings.HasPrefix(k, strings.ToLower(ref.Origin)+"|") {
					parts = append(parts, WordOriginPart{Origin: o.Origin, Type: o.Type, Language: o.Language, Meaning: o.Meaning, FieldSources: o.FieldAttributions})
					break
				}
			}
		}
	}
	return parts
}

// mergeOriginParts returns base plus every part of extra whose (origin|language)
// is not already present in base, preserving order. Used to complete a word's
// origin from the etymology notebook (adding a root the inline origin_parts
// omitted) without duplicating or reordering what the word already declared.
func mergeOriginParts(base, extra []WordOriginPart) []WordOriginPart {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]bool, len(base))
	for _, p := range base {
		seen[strings.ToLower(p.Origin+"|"+p.Language)] = true
	}
	out := base
	for _, p := range extra {
		key := strings.ToLower(p.Origin + "|" + p.Language)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// storySourceFamilies are the families a story's words are read from: the
// story itself and the definitions merged into its scenes.
var storySourceFamilies = []string{notebook.FamilyStories, notebook.FamilyBooks, notebook.FamilyJournals, notebook.FamilyDefinitions}

// buildWordDetail is the word's detail shown in answer feedback, with the
// sources of its fields (meaning, origin, …) resolved with sources. It only
// ever reaches an answer response, never a question.
func buildWordDetail(note *notebook.Note, originMap map[string]notebook.EtymologyOrigin, sources notebook.SourceResolver) WordDetail {
	return WordDetail{
		FieldSources:  sources.ResolveFields(note.Sources),
		Origin:        note.Origin,
		Pronunciation: note.Pronunciation,
		PartOfSpeech:  note.PartOfSpeech,
		Synonyms:      note.Synonyms,
		Antonyms:      note.Antonyms,
		Memo:          note.Memo,
		Note:          note.Note,
		OriginParts:   resolveOriginParts(note.OriginParts, originMap),
	}
}

// ResolveCardsForBatch rebuilds the standard (recognition) Card for each note
// WITHOUT in-memory session state and WITHOUT the due filter, via the SAME
// loader Start uses (includeUnstudied=true) — the serverless-safe submit path.
// Notes that resolve against the same notebooks share ONE card load. See
// ResolveReverseCardsForBatch for the rationale, including why
// originNotebookIDs are needed to disambiguate a word shared across notebooks
// under one sense_id.
//
// errs[i] is nil when cards[i] was found, otherwise it is a coded error
// (apperr) whose detail says why note i has no card (see resolveByNotes). It also returns the
// learning histories its card loads read, keyed by notebook id; a batch submit
// passes them to WithPreloadedHistories so scheduling the answers does not read
// them again.
func (s *Service) ResolveCardsForBatch(userID int64, notes []*notebook.NoteRecord, originNotebookIDs []string) ([]Card, []error, map[string][]notebook.LearningHistory) {
	histories := make(map[string][]notebook.LearningHistory)
	cards, errs := resolveByNotes(notes, originNotebookIDs,
		func(nbIDs []string) ([]Card, error) {
			cards, loaded, err := s.loadCards(userID, nbIDs, true, nil)
			for id, h := range loaded {
				histories[id] = h
			}
			return cards, err
		},
		func(c Card) string { return c.ID }, func(c Card) string { return c.NotebookName })
	return cards, errs, histories
}

// resolveByNotes finds each note's card (by sense id) among the cards of the
// notebooks the note resolves to (see resolveNoteNotebooks). errs[i] is nil
// when note i's card was found; otherwise it is a coded error (apperr.Save*)
// whose detail names the word, its notebooks and why it has no card: the note
// belongs to no notebook, has no sense id, its notebooks failed to load, or
// none of their quiz cards carries its sense id. One note failing never stops
// the others.
//
// Every load runs a round of queries per content table and reads the
// learning history, so the cards of all the notes' notebooks are loaded
// together once. A note whose card that load doesn't hold under one of its
// own notebooks (cardNotebook) — a word shared across notebooks is one card —
// falls back to loading its own notebooks, once per distinct set, exactly as
// a single note would.
func resolveByNotes[C any](notes []*notebook.NoteRecord, originNotebookIDs []string, load func(nbIDs []string) ([]C, error), cardID func(C) string, cardNotebook func(C) string) ([]C, []error) {
	type loadResult struct {
		cards []C
		err   error
	}
	cards := make([]C, len(notes))
	errs := make([]error, len(notes))
	noteNotebooks := make([][]string, len(notes))
	var all []string
	inAll := make(map[string]bool)
	for i, note := range notes {
		nbIDs := resolveNoteNotebooks(note, originNotebookIDs[i])
		switch {
		case len(nbIDs) == 0:
			errs[i] = apperr.Errorf(apperr.SaveNoNotebook, "%q is not in any notebook, so there is nowhere to save the answer", noteWord(note))
		case note.SenseID == "":
			errs[i] = apperr.Errorf(apperr.SaveNoSenseID, "%q has no sense id, so its learning history cannot be found", noteWord(note))
		default:
			noteNotebooks[i] = nbIDs
			for _, id := range nbIDs {
				if !inAll[id] {
					inAll[id] = true
					all = append(all, id)
				}
			}
		}
	}
	if len(all) == 0 {
		return cards, errs
	}

	together, togetherErr := load(all)
	loaded := make(map[string]loadResult)
	for i, note := range notes {
		nbIDs := noteNotebooks[i]
		if nbIDs == nil {
			continue
		}
		if togetherErr == nil {
			own := make(map[string]bool, len(nbIDs))
			for _, id := range nbIDs {
				own[id] = true
			}
			found := false
			for _, c := range together {
				if cardID(c) == note.SenseID && own[cardNotebook(c)] {
					cards[i] = c
					found = true
					break
				}
			}
			if found {
				continue
			}
		}
		word := noteWord(note)
		notebooks := strings.Join(nbIDs, ", ")
		key := strings.Join(nbIDs, "\x00")
		result, ok := loaded[key]
		if !ok {
			result.cards, result.err = load(nbIDs)
			loaded[key] = result
		}
		if result.err != nil {
			errs[i] = apperr.Errorf(apperr.SaveNotebookLoadFailed, "could not load notebook %s to save %q: %w", notebooks, word, result.err)
			continue
		}
		errs[i] = apperr.Errorf(apperr.SaveNotAQuizCard, "%q is not one of the quiz cards in notebook %s (it may be grouped under another word, or no longer in the notebook)", word, notebooks)
		for _, c := range result.cards {
			if cardID(c) == note.SenseID {
				cards[i] = c
				errs[i] = nil
				break
			}
		}
	}
	return cards, errs
}

// noteWord names a note's word as the learner knows it: the expression
// (usage); the entry can be a different form or the definition text.
func noteWord(note *notebook.NoteRecord) string {
	if note.Usage != "" {
		return note.Usage
	}
	return note.Entry
}

// resolveNoteNotebooks returns the notebooks a note's card is loaded from: the
// originating notebook when the note belongs to it (so a word shared across
// notebooks resolves to the card actually quizzed), otherwise every notebook
// the note belongs to (legacy first-match fallback).
func resolveNoteNotebooks(note *notebook.NoteRecord, originNotebookID string) []string {
	seen := map[string]bool{}
	var nbIDs []string
	for _, nn := range note.NotebookNotes {
		if nn.NotebookID != "" && !seen[nn.NotebookID] {
			seen[nn.NotebookID] = true
			nbIDs = append(nbIDs, nn.NotebookID)
		}
	}
	if originNotebookID != "" && seen[originNotebookID] {
		return []string{originNotebookID}
	}
	return nbIDs
}

// LoadCards returns filtered quiz cards for the given notebooks.
// Returns *NotFoundError if any notebook ID does not exist.
//
// When sectionTitlesByID has an entry for a notebook, only cards from
// sections (story events for stories, sub-notebook titles for flashcards)
// matching the listed titles are returned. A nil or empty list for a
// notebook means "all sections".
func (s *Service) LoadCards(userID int64, notebookIDs []string, includeUnstudied bool, sectionTitlesByID map[string][]string) ([]Card, error) {
	cards, _, err := s.loadCards(userID, notebookIDs, includeUnstudied, sectionTitlesByID)
	return cards, err
}

// loadCards is LoadCards that also returns the learning histories it read. The
// cards come in review priority order (orderByReviewPriority).
func (s *Service) loadCards(userID int64, notebookIDs []string, includeUnstudied bool, sectionTitlesByID map[string][]string) ([]Card, map[string][]notebook.LearningHistory, error) {
	reader, err := s.newReader()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to initialize notebook reader: %w", err)
	}

	// Scoped to the notebooks being quizzed — not the whole learning history.
	learningHistories, err := s.loadHistoriesForNotebooks(userID, notebookIDs...)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load learning histories: %w", err)
	}

	cards, err := s.buildCards(reader, userID, notebookIDs, learningHistories, includeUnstudied, sectionTitlesByID)
	if err != nil {
		return nil, nil, err
	}
	indexes := newNotebookIndexes(learningHistories)
	orderByReviewPriority(cards, func(c Card) notebook.ReviewState {
		return cardSeriesState(indexes.of(c.NotebookName), c, notebook.QuizTypeNotebook)
	}, time.Now(), !s.disableShuffle)
	return cards, learningHistories, nil
}

// buildCards builds the Word → Meaning cards of notebookIDs that are due under
// learningHistories. With no histories and includeUnstudied every word of the
// notebooks is a card — the Word → Sentence loader starts from those.
func (s *Service) buildCards(reader *notebook.Reader, userID int64, notebookIDs []string, learningHistories map[string][]notebook.LearningHistory, includeUnstudied bool, sectionTitlesByID map[string][]string) ([]Card, error) {
	visible, err := s.visibleNotebooks(userID)
	if err != nil {
		return nil, fmt.Errorf("resolve notebook visibility: %w", err)
	}
	if err := reader.Preload(visibleIDs(notebookIDs, visible)...); err != nil {
		return nil, err
	}

	storyIndexes := reader.GetStoryIndexes()
	flashcardIndexes := reader.GetFlashcardIndexes()
	originMap := buildOriginMap(reader)

	var cards []Card

	for _, notebookID := range notebookIDs {
		// A private notebook the user doesn't own is treated exactly like a
		// non-existent one (NotFound) so quizzing it by id can't leak its words
		// and existence isn't disclosed (auth Phase 3).
		if !visible(notebookID) {
			return nil, &NotFoundError{NotebookID: notebookID}
		}
		_, isStory := storyIndexes[notebookID]
		_, isFlashcard := flashcardIndexes[notebookID]
		sectionFilter := sectionTitlesByID[notebookID]

		if !isStory && !isFlashcard {
			// Try definitions-only book as fallback. The notebook exists
			// if it's in the definitions index even when no cards are
			// currently due — return empty rather than NotFound so the
			// "Include unstudied" toggle controls visibility instead of
			// the very existence of the notebook.
			if _, ok := reader.GetDefinitionsNotes(notebookID); ok {
				defCards := loadDefinitionCards(reader, notebookID, learningHistories, originMap, sectionFilter, includeUnstudied)
				cards = append(cards, defCards...)
				continue
			}
			return nil, &NotFoundError{NotebookID: notebookID}
		}

		if isStory {
			storyCards, err := s.loadStoryCards(reader, userID, notebookID, learningHistories, includeUnstudied, originMap, sectionFilter)
			if err != nil {
				return nil, fmt.Errorf("failed to load story cards for notebook %q: %w", notebookID, err)
			}
			cards = append(cards, storyCards...)
		}

		if isFlashcard {
			flashCards, err := s.loadFlashcardCards(reader, notebookID, learningHistories, includeUnstudied, originMap, sectionFilter)
			if err != nil {
				return nil, fmt.Errorf("failed to load flashcard cards for notebook %q: %w", notebookID, err)
			}
			cards = append(cards, flashCards...)
			// A composite notebook's definitions family is quizzed with its
			// flashcards (nil when the notebook has none).
			cards = append(cards, loadDefinitionCards(reader, notebookID, learningHistories, originMap, sectionFilter, includeUnstudied)...)
		}
	}

	cards = deduplicateCards(cards)
	// Collapse multi-member concept cards into a single representative
	// card per concept (with members listed). Run AFTER deduplicate so a
	// concept whose head happens to appear in multiple notebooks isn't
	// split. The caller orders the cards afterwards.
	return collapseConceptCards(cards, buildAllConceptIndexes(reader, notebookIDs)), nil
}

// inSectionFilter reports whether title is allowed by filter. An empty
// filter means "no filter" (all sections allowed).
func inSectionFilter(filter []string, title string) bool {
	if len(filter) == 0 {
		return true
	}
	for _, t := range filter {
		if t == title {
			return true
		}
	}
	return false
}

func deduplicateCards(cards []Card) []Card {
	seen := make(map[string]int) // entry -> index in result
	var result []Card
	for _, card := range cards {
		key := strings.ToLower(card.Entry)
		if idx, ok := seen[key]; ok {
			// Keep the card with more examples/contexts
			if len(card.Examples) > len(result[idx].Examples) {
				result[idx] = card
			}
		} else {
			seen[key] = len(result)
			result = append(result, card)
		}
	}
	return result
}

func (s *Service) loadStoryCards(
	reader *notebook.Reader,
	userID int64,
	notebookID string,
	learningHistories map[string][]notebook.LearningHistory,
	includeUnstudied bool,
	originMap map[string]notebook.EtymologyOrigin,
	sectionFilter []string,
) ([]Card, error) {
	stories, err := s.readStoryNotebooksOverlaid(reader, userID, notebookID)
	if err != nil {
		return nil, fmt.Errorf("failed to read story notebook %q: %w", notebookID, err)
	}
	if err := reader.LoadDictionary(notebook.StoryNotes(stories)); err != nil {
		return nil, err
	}

	filtered, err := notebook.FilterStoryNotebooks(
		stories, learningHistories[notebookID], reader.Dictionary(),
		false, includeUnstudied, true, false, notebook.QuizTypeNotebook,
		true, // building cards — resolve meanings for display
	)
	if err != nil {
		return nil, fmt.Errorf("failed to filter story notebook %q: %w", notebookID, err)
	}

	var cards []Card
	for _, story := range filtered {
		if !inSectionFilter(sectionFilter, story.Event) {
			continue
		}
		for _, scene := range story.Scenes {
			for _, definition := range scene.Definitions {
				entry := definition.Definition
				originalEntry := ""
				if entry == "" {
					entry = definition.Expression
				} else {
					originalEntry = definition.Expression
				}

				examples, contexts := buildFromConversations(&scene, &definition)

				cards = append(cards, Card{
					ID:            definition.ID,
					NotebookName:  notebookID,
					StoryTitle:    story.Event,
					SceneTitle:    scene.Title,
					Entry:         entry,
					OriginalEntry: originalEntry,
					Meaning:       definition.Meaning,
					Examples:      examples,
					Contexts:      contexts,
					WordDetail:    buildWordDetail(&definition, originMap, reader.SourceResolver(notebookID, storySourceFamilies...)),
					Images:        definition.Images,
				})
			}
		}
	}

	return cards, nil
}

func (s *Service) loadFlashcardCards(
	reader *notebook.Reader,
	notebookID string,
	learningHistories map[string][]notebook.LearningHistory,
	includeUnstudied bool,
	originMap map[string]notebook.EtymologyOrigin,
	sectionFilter []string,
) ([]Card, error) {
	notebooks, err := reader.ReadFlashcardNotebooks(notebookID)
	if err != nil {
		return nil, fmt.Errorf("failed to read flashcard notebook %q: %w", notebookID, err)
	}
	if err := reader.LoadDictionary(notebook.FlashcardNotes(notebooks)); err != nil {
		return nil, err
	}

	filtered, err := notebook.FilterFlashcardNotebooks(
		notebooks, learningHistories[notebookID], reader.Dictionary(), false, includeUnstudied, notebook.QuizTypeNotebook,
		true, // building cards — resolve meanings for display
	)
	if err != nil {
		return nil, fmt.Errorf("failed to filter flashcard notebook %q: %w", notebookID, err)
	}

	sources := reader.SourceResolver(notebookID, notebook.FamilyFlashcards)
	var cards []Card
	for _, nb := range filtered {
		if !inSectionFilter(sectionFilter, nb.Title) {
			continue
		}
		for _, card := range nb.Cards {
			entry := card.Definition
			originalEntry := ""
			if entry == "" {
				entry = card.Expression
			} else {
				originalEntry = card.Expression
			}

			examples := noteExamples(card.Examples, sources)

			cards = append(cards, Card{
				ID:            card.ID,
				NotebookName:  notebookID,
				StoryTitle:    "flashcards",
				Entry:         entry,
				OriginalEntry: originalEntry,
				Meaning:       card.Meaning,
				Examples:      examples,
				WordDetail:    buildWordDetail(&card, originMap, sources),
				Images:        card.Images,
			})
		}
	}

	return cards, nil
}

// interactiveGradeTimeout bounds the TOTAL time one interactive grade may take —
// the per-user client resolve plus the LLM call and all of its internal retries
// (the provider client's retry loop honors this ctx via retry.Context). Without
// it a slow-but-not-erroring provider, compounded by up to 4 retry attempts with
// backoff, could hang a quiz/relearn card for minutes. This governs only the
// interactive graders below (quiz + relearn), not bulk/import grading, which is
// not on a user-facing hot path.
const interactiveGradeTimeout = 25 * time.Second

// GradeNotebookAnswer grades a meaning answer and returns the result.
// userID selects whose LLM credential backs the grade (resolved per call).
func (s *Service) GradeNotebookAnswer(ctx context.Context, userID int64, card Card, answer string, responseTimeMs int64) (GradeResult, error) {
	// An empty / whitespace-only answer is a miss — grade it wrong
	// deterministically without the LLM (mirrors GradeGrammarBlank). This is the
	// "unanswered → incorrect" path (quiz-ui-invariants U1): revealing answers in
	// Relearn for a word the learner never typed must record a normal miss, not a
	// pass the model might return for a blank.
	if strings.TrimSpace(answer) == "" {
		return emptyAnswerGrade(answer), nil
	}
	ctx, cancel := context.WithTimeout(ctx, interactiveGradeTimeout)
	defer cancel()
	client, err := s.clientResolver.ResolveClient(ctx, userID)
	if err != nil {
		return GradeResult{}, err
	}
	results, err := client.AnswerMeanings(ctx, inference.AnswerMeaningsRequest{
		Expressions: []inference.Expression{
			{
				Expression:        card.Entry,
				Meaning:           answer,
				ReferenceMeaning:  card.referenceMeaning(),
				Contexts:          card.Contexts,
				IsExpressionInput: false,
				ResponseTimeMs:    responseTimeMs,
			},
		},
	})
	if err != nil {
		return GradeResult{}, fmt.Errorf("failed to grade answer: %w", err)
	}
	if len(results.Answers) == 0 {
		return GradeResult{}, fmt.Errorf("no results returned from inference")
	}

	return meaningGradeResult(results.Answers[0], answer, card.referenceMeaning(), inference.DescribeGrader(client)), nil
}

// meaningGradeResult turns the meaning grader's verdict on answer into a
// GradeResult: the reason shown names the expected meaning when the answer is
// wrong, and Grading keeps the model's own reason.
func meaningGradeResult(result inference.AnswerMeaning, answer, referenceMeaning string, grader inference.GraderInfo) GradeResult {
	isCorrect, reason, quality := extractAnswerResult(result)
	return GradeResult{
		Correct: isCorrect,
		Reason:  ensureActionableReason(isCorrect, reason, referenceMeaning),
		Quality: quality,
		Grading: Grading{Answer: answer, By: learning.GradedByModel, Correct: isCorrect, Reason: reason, Grader: grader},
	}
}

// canonicalNoteSurface returns the (usage, entry) identity the reader and
// importer key a note under — notebook.convertNoteToRecord / CanonicalNoteKey,
// i.e. usage = the WORD (Note.Expression), entry = the display surface
// (Note.Definition when the entry has one, else the word). A quiz card carries
// the display surface (card.Entry / card.Expression) plus the underlying word
// (card.OriginalEntry / card.AltForm / card.OriginalExpression), the latter
// empty when it equals the display surface (an entry with no `definition:`).
//
// Learning-history invariant L2: the write MUST resolve the note by the SAME
// identity the read (DBHistoryStore) and the due count use. Saving under the
// raw display surface instead made an id-LESS definitions word (whose shown
// Definition differs from its word) resolve to a phantom note in
// DBLearningRepository.ensureNoteExists — the attempt's log never reached the
// imported note, so the recognition/reverse due pool never dropped after a
// correct answer in DB mode. Keying by (word, displaySurface) lands the log on
// the imported note. Id-bearing words were already fine (resolved by sense_id).
func canonicalNoteSurface(displaySurface, word string) (usage, entry string) {
	if word == "" {
		word = displaySurface
	}
	return word, displaySurface
}

// nextIntervalDays computes the spaced-repetition interval_days for a learning
// log the quiz is about to write, mirroring exactly what the YAML updater's
// AddRecordWithQuality / AddRecordWithQualityForReverse compute for the same
// attempt. In DB-only mode learningRepository.Create no longer runs the updater
// (it inserts the log verbatim), so the interval must be computed here or the
// row is stored with interval_days=0 — the bug this fixes.
//
// Prior logs are resolved through the SAME loadHistories read seam every other
// surface uses and keyed by the SAME canonical note identity (id preferred,
// then the display/original surfaces) the read side uses, so read and write
// never drift (learning-history invariant L2). GetLogsForQuizType selects the
// same per-quiz-type slot the writer lands in (forward/freeform/grammar →
// LearnedLogs, reverse → ReverseLogs, etymology → EtymologyOriginLogs). Any
// OverrideInterval carried by a prior log is honored automatically, because
// NextIntervalForWrite replays the whole chain through RecalculateAll (which
// applies overrides) — identical to the YAML path.
//
// The tentative status is derived from isCorrect alone (success → understood,
// else misunderstood). The freeform/reverse "usable" vs "understood"
// distinction never changes the interval — RecalculateAll's math depends only
// on misunderstood-vs-not and quality — so this yields the same interval as the
// YAML path's isKnownWord handling.
//
// The interval comes from userID's own review schedule (intervals.CalculatorFor).
// Returns 0 when histories cannot be loaded; a first-ever attempt (no priors)
// legitimately yields the ladder's first step (>=1 for a success). An error
// means the user's schedule could not be read.
func (s *Service) nextIntervalDays(
	ctx context.Context,
	userID int64,
	notebookName, id string,
	quizType notebook.QuizType,
	isCorrect bool,
	quality int,
	responseTimeMs int64,
	learnedAt time.Time,
	names ...string,
) (int, error) {
	calculator, err := s.intervals.CalculatorFor(ctx, userID)
	if err != nil {
		return 0, err
	}
	status := notebook.LearnedStatusMisunderstood
	if isCorrect {
		status = notebook.LearnedStatusUnderstood
	}
	tentative := notebook.LearningRecord{
		Status:         status,
		LearnedAt:      notebook.NewDate(learnedAt),
		Quality:        quality,
		ResponseTimeMs: responseTimeMs,
		QuizType:       string(quizType),
	}

	// Reuse a per-request preload when the batch submit path installed one, so a
	// batch of N answers issues ONE scoped history read per distinct notebook
	// instead of one per card. Falls back to a scoped read when this notebook
	// wasn't preloaded (single-answer submits, or a notebook outside the batch).
	histories := preloadedHistories(ctx)
	if _, ok := histories[notebookName]; !ok {
		loaded, err := s.loadHistoriesForNotebooks(userID, notebookName)
		if err != nil {
			return 0, nil
		}
		histories = loaded
	}
	var priorLogs []notebook.LearningRecord
	if expr := notebook.FindExpressionInHistories(histories[notebookName], id, names...); expr != nil {
		priorLogs = expr.GetLogsForQuizType(quizType)
	}
	interval, _ := calculator.NextIntervalForWrite(priorLogs, tentative)
	return interval, nil
}

// SaveResult updates learning history via the repository.
//
// When the card represents a concept (card.ConceptHead != ""), the log
// is written under the head expression so the result lands on the same
// row MergeConcepts consolidated into. Without this, a card whose
// surviving label happens to be a non-head member (post-collapse) would
// be saved as a fresh per-member row — silently undoing the migration
// every time a member-named concept card is graded.
func (s *Service) SaveResult(ctx context.Context, userID int64, card Card, result GradeResult, responseTimeMs int64) error {
	_, err := s.SaveResultInfo(ctx, userID, card, result, responseTimeMs)
	return err
}

// SavedAttempt is the attempt a Save*Info call just wrote.
type SavedAttempt struct {
	// ID is the attempt's learning_logs row id, which Mark as correct /
	// incorrect and Undo identify it by. 0 in YAML mode (no row ids).
	ID int64
	// LearnedAt and NextReviewDate are the response fields, formatted the SAME
	// way GetLatestLearnedInfo formats the latest stored log. The Save*Info
	// methods return them directly so a batch submit doesn't re-read the
	// history once per card just to echo back the date it just wrote.
	LearnedAt      string
	NextReviewDate string
}

// savedAttempt describes the just-written log.
func savedAttempt(log *learning.LearningLog) SavedAttempt {
	saved := SavedAttempt{ID: log.ID, LearnedAt: log.LearnedAt.Format("2006-01-02")}
	if log.IntervalDays > 0 {
		saved.NextReviewDate = log.LearnedAt.AddDate(0, 0, log.IntervalDays).Format("2006-01-02")
	}
	return saved
}

// SaveResultInfo is SaveResult that also returns the attempt it persisted, so
// callers can populate the response without a follow-up GetLatestLearnedInfo
// read (the just-written log IS the latest attempt, so the values are
// identical). See SaveResult for the concept-head redirection notes.
func (s *Service) SaveResultInfo(ctx context.Context, userID int64, card Card, result GradeResult, responseTimeMs int64) (SavedAttempt, error) {
	return s.saveCardResult(ctx, userID, card, result, responseTimeMs, notebook.QuizTypeNotebook)
}

// cardSeriesKey is the key a Card's learning-log series is written and read
// under: the card's sense id and its (usage, entry) names. A concept card is
// redirected to the head's expression; the member card's id no longer
// identifies the target series, so it is dropped and the head resolves by
// expression (legacy routing). Word → Meaning and Word → Sentence writes
// (saveCardResult) and the reads (cardSeries) all use it
// (learning-history invariant L2).
func cardSeriesKey(card Card) (senseID, expression, originalExpression string) {
	if card.ConceptHead != "" {
		return "", card.ConceptHead, ""
	}
	expression, originalExpression = canonicalNoteSurface(card.Entry, card.OriginalEntry)
	return card.ID, expression, originalExpression
}

// saveCardResult writes one attempt at card under quizType's series, keyed by
// cardSeriesKey, and returns it.
func (s *Service) saveCardResult(ctx context.Context, userID int64, card Card, result GradeResult, responseTimeMs int64, quizType notebook.QuizType) (SavedAttempt, error) {
	status := "misunderstood"
	if result.Correct {
		status = "understood"
	}
	senseID, expression, originalExpression := cardSeriesKey(card)
	log := &learning.LearningLog{
		UserID: userID,
		Status: status, LearnedAt: time.Now(), Quality: result.Quality,
		ResponseTimeMs: int(responseTimeMs), QuizType: string(quizType),
		SourceNotebookID: card.NotebookName, NotebookName: card.NotebookName,
		StoryTitle: card.StoryTitle, SceneTitle: card.SceneTitle,
		Expression: expression, OriginalExpression: originalExpression, SenseID: senseID,
		IsCorrect: result.Correct, LearningNotesDir: s.notebooksConfig.LearningNotesDirectory,
	}
	intervalDays, err := s.nextIntervalDays(ctx, userID, card.NotebookName, senseID, quizType, result.Correct, result.Quality, responseTimeMs, log.LearnedAt, expression, originalExpression)
	if err != nil {
		return SavedAttempt{}, fmt.Errorf("schedule learning log for %q: %w", card.NotebookName, err)
	}
	log.IntervalDays = intervalDays
	if err := s.learningRepository.Create(ctx, log); err != nil {
		return SavedAttempt{}, fmt.Errorf("save learning log for %q: %w", card.NotebookName, err)
	}
	s.recordAnswerGrade(ctx, cardAnswerGrade(userID, card, result, quizType, log.ID))
	return savedAttempt(log), nil
}

// storyHasContent reports whether any scene carries prose or dialogue worth
// rendering in the content reader. Flashcards and definitions-only books
// return false because they have neither statements nor conversations.
// storySectionSummaries returns per-story counts in document order. The
// notebook-level filtered slice is regrouped by story event so we don't
// re-run FilterStoryNotebooks once per story; reverse and etymology counts
// are computed directly off the raw stories slice (those filters live in
// dedicated counters and don't share FilterStoryNotebooks' due-check).
func storySectionSummaries(
	stories []notebook.StoryNotebook,
	filtered []notebook.StoryNotebook,
	histories []notebook.LearningHistory,
	includeUnstudied bool,
) []NotebookSectionSummary {
	filteredByEvent := make(map[string][]notebook.StoryNotebook, len(filtered))
	for _, story := range filtered {
		filteredByEvent[story.Event] = append(filteredByEvent[story.Event], story)
	}

	seen := make(map[string]struct{}, len(stories))
	var sections []NotebookSectionSummary
	for _, story := range stories {
		if story.Event == "" {
			continue
		}
		if _, ok := seen[story.Event]; ok {
			continue
		}
		seen[story.Event] = struct{}{}
		one := []notebook.StoryNotebook{story}
		standardKeys := storyDefinitionKeys(filteredByEvent[story.Event])
		reverseKeys := reverseStoryDefinitionKeys(one, histories, includeUnstudied)
		sections = append(sections, NotebookSectionSummary{
			Title:                story.Event,
			ReviewCount:          len(standardKeys),
			ReverseReviewCount:   len(reverseKeys),
			CombinedReviewCount:  countUnion(standardKeys, reverseKeys),
			SentenceReviewCounts: sentenceReviewCounts(storySentenceKeys(one, histories), standardKeys, reverseKeys),
			EtymologyReviewCount: countStoryEtymologyDefinitions(one),
		})
	}
	return sections
}

// flashcardSectionSummaries returns per-flashcard-file counts. Each
// FlashcardNotebook's Title is the section, mirroring storySectionSummaries.
func flashcardSectionSummaries(
	notebooks []notebook.FlashcardNotebook,
	filtered []notebook.FlashcardNotebook,
	histories []notebook.LearningHistory,
	includeUnstudied bool,
) []NotebookSectionSummary {
	filteredByTitle := make(map[string][]notebook.FlashcardNotebook, len(filtered))
	for _, nb := range filtered {
		filteredByTitle[nb.Title] = append(filteredByTitle[nb.Title], nb)
	}

	seen := make(map[string]struct{}, len(notebooks))
	var sections []NotebookSectionSummary
	for _, nb := range notebooks {
		if nb.Title == "" {
			continue
		}
		if _, ok := seen[nb.Title]; ok {
			continue
		}
		seen[nb.Title] = struct{}{}
		one := []notebook.FlashcardNotebook{nb}
		standardKeys := flashcardCardKeys(filteredByTitle[nb.Title])
		reverseKeys := reverseFlashcardCardKeys(one, histories, includeUnstudied)
		sections = append(sections, NotebookSectionSummary{
			Title:                nb.Title,
			ReviewCount:          len(standardKeys),
			ReverseReviewCount:   len(reverseKeys),
			CombinedReviewCount:  countUnion(standardKeys, reverseKeys),
			SentenceReviewCounts: sentenceReviewCounts(flashcardSentenceKeys(one, histories), standardKeys, reverseKeys),
			EtymologyReviewCount: countFlashcardEtymologyCards(one),
		})
	}
	return sections
}

func storyHasContent(stories []notebook.StoryNotebook) bool {
	for _, story := range stories {
		for _, scene := range story.Scenes {
			if len(scene.Statements) > 0 || len(scene.Conversations) > 0 {
				return true
			}
		}
	}
	return false
}

func countStoryDefinitions(stories []notebook.StoryNotebook) int {
	return len(storyDefinitionKeys(stories))
}

// storyDefinitionKeys returns the lowercased entry (Definition, else
// Expression) of every definition in stories — the word identity the summary
// counts dedupe by, shared with the reverse key sets so a Standard + Reverse
// count can take their union.
func storyDefinitionKeys(stories []notebook.StoryNotebook) map[string]struct{} {
	seen := make(map[string]struct{})
	for _, story := range stories {
		for _, scene := range story.Scenes {
			for _, def := range scene.Definitions {
				entry := def.Definition
				if entry == "" {
					entry = def.Expression
				}
				seen[strings.ToLower(entry)] = struct{}{}
			}
		}
	}
	return seen
}

// countUnion returns how many distinct keys a and b hold together: the number
// of words a combined Standard + Reverse session asks, where a word due in both
// directions is asked once.
func countUnion(a, b map[string]struct{}) int {
	n := len(a)
	for k := range b {
		if _, ok := a[k]; !ok {
			n++
		}
	}
	return n
}

// countDefinitionEntries returns the STRUCTURAL number of vocabulary entries a
// definitions-only book has — every note with a meaning, deduped by concept
// head (mirroring how the quiz surfaces one card per concept). It applies no
// spaced-repetition/skip gate and ignores includeUnstudied, so it reports how
// many words COULD be quizzed rather than how many are currently due. Used to
// decide whether the book appears on the Vocabulary tab at all.
func countDefinitionEntries(defs map[string]map[string][]notebook.Note, conceptHeads map[string]string) int {
	seenConcept := make(map[string]bool)
	count := 0
	for storyTitle, sceneDefs := range defs {
		for sceneTitle, notes := range sceneDefs {
			for i := range notes {
				note := &notes[i]
				if note.Meaning == "" {
					continue
				}
				if _, isConceptExpr := conceptHeads[note.Expression]; isConceptExpr {
					canonical := canonicalDefinitionExpression(note.Expression, conceptHeads)
					conceptKey := storyTitle + "|" + sceneTitle + "|" + canonical
					if seenConcept[conceptKey] {
						continue
					}
					seenConcept[conceptKey] = true
				}
				count++
			}
		}
	}
	return count
}

func countStoryEtymologyDefinitions(stories []notebook.StoryNotebook) int {
	count := 0
	for _, story := range stories {
		for _, scene := range story.Scenes {
			for _, def := range scene.Definitions {
				if len(def.OriginParts) > 0 {
					count++
				}
			}
		}
	}
	return count
}

func countFlashcardEtymologyCards(notebooks []notebook.FlashcardNotebook) int {
	count := 0
	for _, nb := range notebooks {
		for _, card := range nb.Cards {
			if len(card.OriginParts) > 0 {
				count++
			}
		}
	}
	return count
}

// isEligibleForReverseQuiz returns true if a note has the data needed for reverse quiz
// (shows meaning, asks for the word — requires a non-empty meaning and non-unusable level).
func isEligibleForReverseQuiz(note *notebook.Note) bool {
	return note.Meaning != "" && note.Level != notebook.ExpressionLevelUnusable
}

func reverseStoryDefinitionKeys(stories []notebook.StoryNotebook, histories []notebook.LearningHistory, includeUnstudied bool) map[string]struct{} {
	seen := make(map[string]struct{})
	for _, story := range stories {
		for _, scene := range story.Scenes {
			for i := range scene.Definitions {
				def := &scene.Definitions[i]
				if !isEligibleForReverseQuiz(def) {
					continue
				}
				// Mirror loadStoryReverseCards: a word excluded from the reverse
				// quiz (skipped_at set via SkipWord) is never served, so it must
				// not be counted either — otherwise the start-screen badge
				// over-counts vs LoadReverseCards (display = reality).
				if isExpressionSkippedInHistory(histories, story.Event, scene.Title, def, notebook.QuizTypeReverse, nil) {
					continue
				}
				if needsReverseReview(histories, story.Event, scene.Title, def, includeUnstudied) {
					expr := def.Expression
					if def.Definition != "" {
						expr = def.Definition
					}
					seen[strings.ToLower(expr)] = struct{}{}
				}
			}
		}
	}
	return seen
}

func reverseFlashcardCardKeys(notebooks []notebook.FlashcardNotebook, histories []notebook.LearningHistory, includeUnstudied bool) map[string]struct{} {
	seen := make(map[string]struct{})
	for _, nb := range notebooks {
		for i := range nb.Cards {
			card := &nb.Cards[i]
			if !isEligibleForReverseQuiz(card) {
				continue
			}
			// Mirror loadFlashcardReverseCards: a reverse-skipped_at word is
			// never served, so exclude it from the count too (display = reality).
			if isExpressionSkippedInHistory(histories, nb.Title, "", card, notebook.QuizTypeReverse, nil) {
				continue
			}
			if needsReverseFlashcardReview(histories, nb.Title, card, includeUnstudied) {
				expr := card.Expression
				if card.Definition != "" {
					expr = card.Definition
				}
				seen[strings.ToLower(expr)] = struct{}{}
			}
		}
	}
	return seen
}

func countFlashcardCards(notebooks []notebook.FlashcardNotebook) int {
	return len(flashcardCardKeys(notebooks))
}

// flashcardCardKeys is storyDefinitionKeys for flashcard notebooks.
func flashcardCardKeys(notebooks []notebook.FlashcardNotebook) map[string]struct{} {
	seen := make(map[string]struct{})
	for _, nb := range notebooks {
		for _, card := range nb.Cards {
			entry := card.Definition
			if entry == "" {
				entry = card.Expression
			}
			seen[strings.ToLower(entry)] = struct{}{}
		}
	}
	return seen
}

// maxStatementExamples caps how many prose sentences a single card pulls as
// examples, so a chapter-sized book scene (many statements) can't flood one card.
const maxStatementExamples = 3

func buildFromConversations(scene *notebook.StoryScene, definition *notebook.Note) ([]Example, []inference.Context) {
	var examples []Example
	var contexts []inference.Context
	add := func(text, speaker string) {
		examples = append(examples, Example{Text: text, Speaker: speaker})
		contexts = append(contexts, inference.Context{Context: text, ReferenceDefinition: definition.Meaning})
	}

	for _, conv := range scene.Conversations {
		if conv.Quote == "" {
			continue
		}
		if !containsExpression(strings.ToLower(conv.Quote), definition.Expression, definition.Definition) {
			continue
		}
		add(notebook.ConvertMarkersInText(conv.Quote, nil, notebook.ConversionStylePlain, ""), conv.Speaker)
	}

	// Prose (books and statement-based stories) carries its text as statements,
	// not dialogue, so pull the sentence(s) containing the word as the
	// example/context too. Without this a word registered in a Gutenberg book has
	// NO example from the book on its quiz card (and the reverse quiz has nothing
	// to mask). Capped so a whole-chapter scene doesn't overwhelm the card.
	statementExamples := 0
	for _, stmt := range scene.Statements {
		if statementExamples >= maxStatementExamples {
			break
		}
		cleaned := notebook.ConvertMarkersInText(stmt, nil, notebook.ConversionStylePlain, "")
		if strings.TrimSpace(cleaned) == "" {
			continue
		}
		if !containsExpression(strings.ToLower(cleaned), definition.Expression, definition.Definition) {
			continue
		}
		add(cleaned, "")
		statementExamples++
	}
	return examples, contexts
}

func containsExpression(textLower, expression, definition string) bool {
	if strings.Contains(textLower, strings.ToLower(expression)) {
		return true
	}
	if definition != "" && strings.Contains(textLower, strings.ToLower(definition)) {
		return true
	}
	return false
}

// ensureActionableReason guarantees that an INCORRECT verdict tells the learner
// what a correct answer should have been. The grader prompt already asks the
// model to quote the reference definition in its reason, but a model can still
// return a bare "too vague" with no corrective target. When the verdict is wrong
// and we hold a reference meaning the reason does not already surface, append the
// expected answer so recognition-quiz feedback is never a dead-end critique.
func ensureActionableReason(correct bool, reason, referenceMeaning string) string {
	if correct || strings.TrimSpace(referenceMeaning) == "" {
		return reason
	}
	if strings.Contains(strings.ToLower(reason), strings.ToLower(referenceMeaning)) {
		return reason
	}
	expected := fmt.Sprintf("Expected answer: %q.", referenceMeaning)
	if strings.TrimSpace(reason) == "" {
		return expected
	}
	return strings.TrimRight(strings.TrimSpace(reason), ".") + ". " + expected
}

func extractAnswerResult(result inference.AnswerMeaning) (isCorrect bool, reason string, quality int) {
	if len(result.AnswersForContext) == 0 {
		return false, "", 1
	}

	first := result.AnswersForContext[0]
	isCorrect = first.Correct
	reason = first.Reason
	quality = first.Quality

	if quality == 0 {
		if isCorrect {
			quality = 4
		} else {
			quality = 1
		}
	}

	if !isCorrect && quality >= 3 {
		quality = 2
	}

	return isCorrect, reason, quality
}

// ReverseCard represents a reverse quiz card.
type ReverseCard struct {
	ID           string // stable source-entry identity (Note.ID); "" for legacy
	NotebookName string
	StoryTitle   string
	SceneTitle   string
	Meaning      string
	Contexts     []ReverseContext
	Expression   string // original expression to guess
	AltForm      string // alternate inflected form (Note.Definition when set), used for masking
	WordDetail   WordDetail
	Images       []string

	// ConceptHead, ConceptMembers, ConceptMeaning carry concept context when
	// this card represents a definitions-side concept (see Card for details).
	// Reverse quizzes prompt with ConceptMeaning and accept ANY member as a
	// correct answer.
	ConceptHead    string
	ConceptMembers []string
	ConceptMeaning string

	// AcceptedForms lists every form this card accepts as the answer: the
	// lemma, the alt form, the highlight of each shown example and, for a
	// family concept, every member (see reverseAcceptedForms). It is grading-only and never sent to
	// the client, since it would reveal the answer.
	AcceptedForms []string
}

// ReverseContext represents a context sentence with masking info.
type ReverseContext struct {
	Context       string
	MaskedContext string
	// Highlight is the example's surface form that was masked, if any.
	Highlight string
}

// ResolveReverseCardsForBatch rebuilds the ReverseCard for each note WITHOUT any
// in-memory session state and WITHOUT the due filter, by re-running the SAME
// loader Start uses (so concept-collapse / contexts stay consistent — no path
// divergence, L2). It loads the note's notebooks with includeUnstudied=true (a
// superset of anything Start could have shown) and returns the card whose
// stable sense-id (ReverseCard.ID) matches. This is the serverless-safe submit
// path: the card is reconstructed from the note's identity, not a process map.
//
// originNotebookID names the notebook the learner was actually quizzed from.
// A word can live in several notebooks under ONE globally-unique sense_id
// (note_id) yet carry a DIFFERENT meaning/example/part-of-speech in each, so
// the bare sense_id is ambiguous: a naive first-match returns whichever
// notebook's card the loader happens to emit first, and the feedback page then
// shows the wrong notebook's meaning. Scoping resolution to originNotebookID
// keeps a shared word's feedback faithful to the card the learner saw. It is
// the ONLY disambiguator (the learning-log series stays one-per-sense_id, L4).
// Empty (legacy clients that don't echo the notebook) falls back to the old
// first-match behavior.
//
// errs[i] and the returned histories are as in ResolveCardsForBatch.
func (s *Service) ResolveReverseCardsForBatch(userID int64, notes []*notebook.NoteRecord, originNotebookIDs []string) ([]ReverseCard, []error, map[string][]notebook.LearningHistory) {
	histories := make(map[string][]notebook.LearningHistory)
	cards, errs := resolveByNotes(notes, originNotebookIDs,
		func(nbIDs []string) ([]ReverseCard, error) {
			cards, loaded, err := s.loadReverseCards(userID, nbIDs, false, true, nil, nil)
			for id, h := range loaded {
				histories[id] = h
			}
			return cards, err
		},
		func(c ReverseCard) string { return c.ID }, func(c ReverseCard) string { return c.NotebookName })
	return cards, errs, histories
}

// LoadReverseCards loads reverse quiz cards for the given notebooks.
//
// sectionTitlesByID narrows results to the listed sections per notebook (see
// LoadCards). A nil/empty list for a notebook means "all sections".
func (s *Service) LoadReverseCards(userID int64, notebookIDs []string, listMissingContext, includeUnstudied bool, sectionTitlesByID map[string][]string) ([]ReverseCard, error) {
	cards, _, err := s.loadReverseCards(userID, notebookIDs, listMissingContext, includeUnstudied, sectionTitlesByID, nil)
	return cards, err
}

// LoadReverseCardsExcludingStandard is LoadReverseCards for a combined
// Standard + Reverse session: every word the standard quiz serves for the same
// selection is dropped, so a word due in both directions is asked once, in
// Standard, and stays due in Reverse for a later session. Asking it both ways
// would leak: the Standard card shows the word (the Reverse answer) and the
// Reverse feedback shows the meaning (the Standard answer).
func (s *Service) LoadReverseCardsExcludingStandard(userID int64, notebookIDs []string, includeUnstudied bool, sectionTitlesByID map[string][]string) ([]ReverseCard, error) {
	standard, err := s.LoadCards(userID, notebookIDs, includeUnstudied, sectionTitlesByID)
	if err != nil {
		return nil, err
	}
	served := make(map[string]struct{})
	for _, c := range standard {
		for _, k := range standardCardWordKeys(c) {
			served[k] = struct{}{}
		}
	}
	cards, _, err := s.loadReverseCards(userID, notebookIDs, false, includeUnstudied, sectionTitlesByID, served)
	return cards, err
}

// standardCardWordKeys and reverseCardWordKeys name the word a card asks
// about: its stable sense id plus every surface form the card is known by
// (lemma, inflected form, concept head). A standard and a reverse card for the
// same word always share at least one key.
func standardCardWordKeys(c Card) []string {
	return wordKeys(c.ID, c.Entry, c.OriginalEntry, c.ConceptHead)
}

func reverseCardWordKeys(c ReverseCard) []string {
	return wordKeys(c.ID, c.Expression, c.AltForm, c.ConceptHead)
}

func wordKeys(id string, forms ...string) []string {
	var keys []string
	if id != "" {
		keys = append(keys, "id:"+id)
	}
	for _, f := range forms {
		if f != "" {
			keys = append(keys, "word:"+strings.ToLower(f))
		}
	}
	return keys
}

// loadReverseCards is LoadReverseCards that also returns the learning
// histories it read. A card matching any key in exclude (see
// reverseCardWordKeys) is dropped before the session order and spoiler masks
// are built; nil keeps every card.
func (s *Service) loadReverseCards(userID int64, notebookIDs []string, listMissingContext, includeUnstudied bool, sectionTitlesByID map[string][]string, exclude map[string]struct{}) ([]ReverseCard, map[string][]notebook.LearningHistory, error) {
	reader, err := s.newReader()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to initialize notebook reader: %w", err)
	}

	// Scoped to the notebooks being quizzed — not the whole learning history.
	learningHistories, err := s.loadHistoriesForNotebooks(userID, notebookIDs...)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load learning histories: %w", err)
	}

	visible, err := s.visibleNotebooks(userID)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve notebook visibility: %w", err)
	}

	if err := reader.Preload(visibleIDs(notebookIDs, visible)...); err != nil {
		return nil, nil, err
	}

	storyIndexes := reader.GetStoryIndexes()
	flashcardIndexes := reader.GetFlashcardIndexes()
	originMap := buildOriginMap(reader)

	var cards []ReverseCard

	for _, notebookID := range notebookIDs {
		// See LoadCards: a private notebook the user doesn't own is NotFound.
		if !visible(notebookID) {
			return nil, nil, &NotFoundError{NotebookID: notebookID}
		}
		_, isStory := storyIndexes[notebookID]
		_, isFlashcard := flashcardIndexes[notebookID]
		sectionFilter := sectionTitlesByID[notebookID]

		if !isStory && !isFlashcard {
			// Try definitions-only book as fallback. Mirror LoadCards
			// behaviour: a notebook that exists in the definitions index
			// must return whatever cards qualify (possibly zero — e.g.
			// every word is skipped or unstudied) instead of NotFound,
			// which would otherwise abort the entire multi-notebook
			// session over an empty book.
			if _, ok := reader.GetDefinitionsNotes(notebookID); ok {
				defCards := loadDefinitionReverseCards(reader, notebookID, learningHistories, originMap, sectionFilter, includeUnstudied)
				cards = append(cards, defCards...)
				continue
			}
			return nil, nil, &NotFoundError{NotebookID: notebookID}
		}

		if isStory {
			reverseCards, err := s.loadStoryReverseCards(reader, userID, notebookID, learningHistories, listMissingContext, includeUnstudied, originMap, sectionFilter)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to load story reverse cards for notebook %q: %w", notebookID, err)
			}
			cards = append(cards, reverseCards...)
		}

		if isFlashcard {
			reverseCards, err := s.loadFlashcardReverseCards(reader, notebookID, learningHistories, listMissingContext, includeUnstudied, originMap, sectionFilter)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to load flashcard reverse cards for notebook %q: %w", notebookID, err)
			}
			cards = append(cards, reverseCards...)
			// A composite notebook's definitions family (see buildCards).
			cards = append(cards, loadDefinitionReverseCards(reader, notebookID, learningHistories, originMap, sectionFilter, includeUnstudied)...)
		}
	}

	cards = deduplicateReverseCards(cards)
	// Collapse member rows into one concept card per concept, mirroring
	// LoadCards. Run before ordering so concept ordering is stable.
	cards = collapseConceptReverseCards(cards, buildAllConceptIndexes(reader, notebookIDs))
	if exclude != nil {
		cards = slices.DeleteFunc(cards, func(c ReverseCard) bool {
			for _, k := range reverseCardWordKeys(c) {
				if _, ok := exclude[k]; ok {
					return true
				}
			}
			return false
		})
	}
	for i := range cards {
		cards[i].AcceptedForms = reverseAcceptedForms(cards[i])
	}
	indexes := newNotebookIndexes(learningHistories)
	orderByReviewPriority(cards, func(c ReverseCard) notebook.ReviewState {
		return reverseCardSeriesState(indexes.of(c.NotebookName), c)
	}, time.Now(), !s.disableShuffle)
	applyForwardMask(cards)
	return cards, learningHistories, nil
}

// applyForwardMask updates each card's MaskedContext to also hide the
// expressions of all cards that come AFTER it in the session order. This
// prevents shared example sentences from leaking the answers of upcoming
// cards. Words from cards that have already been asked remain visible.
//
// The current card's expression is masked with "______" (the standard quiz
// blank), while future cards' expressions use "[...]" so users can
// distinguish the blank they need to fill from words hidden for spoiler
// protection.
func applyForwardMask(cards []ReverseCard) {
	// Each context is checked against every later card, so masking runs
	// n²/2 times per session; nearly all of those expressions don't occur in
	// the context at all. maybeOccurs rules them out with a substring test
	// before maskOccurrencesAs compiles a regexp.
	futureTargets := make([][]maskTarget, len(cards))
	for k := range cards {
		futureTargets[k] = append(futureTargets[k], newMaskTarget(cards[k].Expression))
		if cards[k].AltForm != "" {
			futureTargets[k] = append(futureTargets[k], newMaskTarget(cards[k].AltForm))
		}
	}
	for i := range cards {
		for j := range cards[i].Contexts {
			// Start from the already-masked text, not the raw Context: the
			// loaders (reverseHintContext / buildReverseContexts) blank the
			// current card's answer using its `highlight`, which is the ONLY
			// thing that hides an inflected/irregular surface form (e.g. lemma
			// "integrate" appearing as "integrates"). Rebuilding from raw
			// Context here would mask only the bare lemma and re-expose the
			// inflected answer. This pass then only ADDS the cross-card
			// spoiler masking on top. Fall back to raw Context if a loader ever
			// leaves MaskedContext empty, so nothing regresses.
			ctx := cards[i].Contexts[j].MaskedContext
			if ctx == "" {
				ctx = cards[i].Contexts[j].Context
			}
			// Mask the current card's expression with standard blank
			// (idempotent/harmless on text the highlight already blanked).
			ctx = maskOccurrences(ctx, cards[i].Expression)
			if cards[i].AltForm != "" {
				ctx = maskOccurrences(ctx, cards[i].AltForm)
			}
			// Mask future cards' expressions with a distinct marker. The
			// pre-check reads the text before these masks: masking only swaps
			// a match for "[...]", so it never makes a later target appear.
			lower, ascii := strings.ToLower(ctx), isASCII(ctx)
			for k := i + 1; k < len(cards); k++ {
				for _, target := range futureTargets[k] {
					if target.maybeOccurs(lower, ascii) {
						ctx = maskOccurrencesAs(ctx, target.text, "[...]")
					}
				}
			}
			cards[i].Contexts[j].MaskedContext = ctx
		}
	}
}

// maskTarget is an expression applyForwardMask may mask, prepared once for the
// substring pre-check.
type maskTarget struct {
	text  string
	lower string
	ascii bool
}

func newMaskTarget(text string) maskTarget {
	return maskTarget{text: text, lower: strings.ToLower(text), ascii: isASCII(text)}
}

// maybeOccurs reports whether the target could occur in a context (given
// lowercased, with whether it is ASCII). It is false only when it certainly
// doesn't: for ASCII text a lowercase substring test is exactly what
// maskOccurrencesAs's case-insensitive match needs; other text (where Unicode
// case folding can match beyond strings.ToLower) is always masked.
func (t maskTarget) maybeOccurs(lowerContext string, asciiContext bool) bool {
	if t.text == "" {
		return false
	}
	if !t.ascii || !asciiContext {
		return true
	}
	return strings.Contains(lowerContext, t.lower)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func deduplicateReverseCards(cards []ReverseCard) []ReverseCard {
	seen := make(map[string]int) // expression -> index in result
	var result []ReverseCard
	for _, card := range cards {
		expr := strings.ToLower(card.Expression)
		if idx, ok := seen[expr]; ok {
			if len(card.Contexts) > len(result[idx].Contexts) {
				result[idx] = card
			}
		} else {
			seen[expr] = len(result)
			result = append(result, card)
		}
	}
	return result
}

func (s *Service) loadStoryReverseCards(
	reader *notebook.Reader,
	userID int64,
	notebookID string,
	learningHistories map[string][]notebook.LearningHistory,
	listMissingContext bool,
	includeUnstudied bool,
	originMap map[string]notebook.EtymologyOrigin,
	sectionFilter []string,
) ([]ReverseCard, error) {
	stories, err := s.readStoryNotebooksOverlaid(reader, userID, notebookID)
	if err != nil {
		return nil, fmt.Errorf("failed to read story notebook %q: %w", notebookID, err)
	}

	var cards []ReverseCard
	for _, story := range stories {
		if !inSectionFilter(sectionFilter, story.Event) {
			continue
		}
		for _, scene := range story.Scenes {
			for _, definition := range scene.Definitions {
				if !isEligibleForReverseQuiz(&definition) {
					continue
				}

				expression := definition.Expression
				altForm := ""
				if definition.Definition != "" {
					expression = definition.Definition
					altForm = definition.Expression
				}

				// Skip words marked as skipped from reverse mode
				if isExpressionSkippedInHistory(learningHistories[notebookID], story.Event, scene.Title, &definition, notebook.QuizTypeReverse, nil) {
					continue
				}

				contexts := buildReverseContexts(&scene, &definition)

				if listMissingContext {
					if len(contexts) > 0 {
						continue
					}
				} else {
					needsReview := needsReverseReview(learningHistories[notebookID], story.Event, scene.Title, &definition, includeUnstudied)
					if !needsReview {
						continue
					}
				}

				cards = append(cards, ReverseCard{
					ID:           definition.ID,
					NotebookName: notebookID,
					StoryTitle:   story.Event,
					SceneTitle:   scene.Title,
					Meaning:      definition.Meaning,
					Contexts:     contexts,
					Expression:   expression,
					AltForm:      altForm,
					WordDetail:   buildWordDetail(&definition, originMap, reader.SourceResolver(notebookID, storySourceFamilies...)),
					Images:       definition.Images,
				})
			}
		}
	}

	return cards, nil
}

func (s *Service) loadFlashcardReverseCards(
	reader *notebook.Reader,
	notebookID string,
	learningHistories map[string][]notebook.LearningHistory,
	listMissingContext bool,
	includeUnstudied bool,
	originMap map[string]notebook.EtymologyOrigin,
	sectionFilter []string,
) ([]ReverseCard, error) {
	notebooks, err := reader.ReadFlashcardNotebooks(notebookID)
	if err != nil {
		return nil, fmt.Errorf("failed to read flashcard notebook %q: %w", notebookID, err)
	}

	var cards []ReverseCard
	for _, nb := range notebooks {
		if !inSectionFilter(sectionFilter, nb.Title) {
			continue
		}
		for _, card := range nb.Cards {
			if !isEligibleForReverseQuiz(&card) {
				continue
			}

			expression := card.Expression
			altForm := ""
			if card.Definition != "" {
				expression = card.Definition
				altForm = card.Expression
			}

			// Skip words marked as skipped from reverse mode
			if isExpressionSkippedInHistory(learningHistories[notebookID], nb.Title, "", &card, notebook.QuizTypeReverse, nil) {
				continue
			}

			var contexts []ReverseContext
			for _, ex := range card.Examples {
				// Show the example only if masking actually hid the answer; an
				// inflected surface form the lemma can't whole-word match is only
				// shown when a highlight names it, otherwise it is dropped so the
				// reverse hint never reveals the answer.
				if rc, ok := reverseHintContext(ex.Text, card.Expression, card.Definition, ex.Highlight); ok {
					contexts = append(contexts, rc)
				}
			}

			if listMissingContext {
				if len(contexts) > 0 {
					continue
				}
			} else if !s.disableShuffle {
				// When disableShuffle is set (test mode), bypass the
				// spaced-repetition due-check so every fixture card is
				// reachable regardless of accumulated learning history.
				needsReview := needsReverseFlashcardReview(learningHistories[notebookID], nb.Title, &card, includeUnstudied)
				if !needsReview {
					continue
				}
			}

			cards = append(cards, ReverseCard{
				ID:           card.ID,
				NotebookName: notebookID,
				StoryTitle:   "flashcards",
				SceneTitle:   "",
				Meaning:      card.Meaning,
				Contexts:     contexts,
				Expression:   expression,
				AltForm:      altForm,
				WordDetail:   buildWordDetail(&card, originMap, reader.SourceResolver(notebookID, notebook.FamilyFlashcards)),
				Images:       card.Images,
			})
		}
	}

	return cards, nil
}

// maskWord blanks out every occurrence of the expression, its Definition
// alt-form, and the per-example highlight (any of which may be empty). The
// highlight covers irregular inflections the lemma can't derive (e.g. lemma
// "go", highlight "went"), so the reverse quiz never leaks the answer.
func maskWord(context, expression, definition, highlight string) string {
	context = maskOccurrences(context, expression)
	if definition != "" {
		context = maskOccurrences(context, definition)
	}
	if highlight != "" {
		context = maskOccurrences(context, highlight)
	}
	return context
}

// reverseHintContext masks the answer in one example sentence for a reverse-quiz
// hint and reports whether it is SAFE to show. maskOccurrences only blanks
// WHOLE-word matches of the expression / alt form / highlight, so an inflected
// surface form the lemma cannot match (e.g. lemma "evict" in "evicted") is left
// visible unless a highlight names it. Rather than reveal the answer, this drops
// any example whose masked text STILL contains the expression / alt form /
// highlight as a substring — so a reverse surface NEVER renders an unmasked
// example containing the answer (an inflected example must carry a `highlight`
// to be shown). It also drops any example where masking replaced NOTHING: a
// variant surface form with no highlight (e.g. "let the whole cat out of the
// bag" for "let the cat out of the bag") contains none of the targets, yet the
// raw sentence still gives the answer away. ok=false means "do not show this
// example as a reverse hint".
func reverseHintContext(text, expression, altForm, highlight string) (ReverseContext, bool) {
	masked := maskWord(text, expression, altForm, highlight)
	if masked == text {
		return ReverseContext{}, false
	}
	low := strings.ToLower(masked)
	for _, target := range []string{expression, altForm, highlight} {
		if target == "" {
			continue
		}
		if strings.Contains(low, strings.ToLower(target)) {
			return ReverseContext{}, false
		}
	}
	return ReverseContext{Context: text, MaskedContext: masked, Highlight: highlight}, true
}

// maskOccurrences replaces every case-insensitive occurrence of target in
// context with "______". It uses \b for word-character boundaries (so partial
// matches like "questioning" don't match "question") and falls back to a
// non-word/start-of-string boundary on either side when target itself starts
// or ends with a non-word character (e.g. "#1 fan").
func maskOccurrences(context, target string) string {
	return maskOccurrencesAs(context, target, "______")
}

func maskOccurrencesAs(context, target, replacement string) string {
	if target == "" {
		return context
	}
	runes := []rune(target)
	left := `\b`
	if !isWordChar(runes[0]) {
		left = `(?:^|[^\w])`
	}
	right := `\b`
	if !isWordChar(runes[len(runes)-1]) {
		right = `(?:[^\w]|$)`
	}
	re := regexp.MustCompile(`(?i)` + left + regexp.QuoteMeta(target) + right)
	targetLower := strings.ToLower(target)
	return re.ReplaceAllStringFunc(context, func(match string) string {
		idx := strings.Index(strings.ToLower(match), targetLower)
		if idx < 0 {
			return replacement
		}
		return match[:idx] + replacement + match[idx+len(target):]
	})
}

func isWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// containsExpressionWord reports whether the text contains the expression or
// a close English inflection of it, case-insensitively. It is used to
// safety-net the grading model: self-definition reasons must never fire when
// the expression word (or its stem) is absent from the user's answer.
//
// For single-word expressions of length >= 5 it drops the last character to
// form a stem, so "happy" (stem "happ") matches both "happy" and "happiness".
// Multi-word expressions and short words are matched literally.
func containsExpressionWord(text, expression string) bool {
	text = strings.ToLower(text)
	expr := strings.ToLower(strings.TrimSpace(expression))
	if expr == "" {
		return false
	}
	stem := expr
	if !strings.Contains(expr, " ") && len([]rune(expr)) >= 5 {
		r := []rune(expr)
		stem = string(r[:len(r)-1])
	}
	return strings.Contains(text, stem)
}

func buildReverseContexts(scene *notebook.StoryScene, definition *notebook.Note) []ReverseContext {
	var contexts []ReverseContext
	for _, conv := range scene.Conversations {
		if conv.Quote == "" {
			continue
		}

		quoteLower := strings.ToLower(conv.Quote)
		if !containsExpression(quoteLower, definition.Expression, definition.Definition) {
			continue
		}

		cleaned := notebook.ConvertMarkersInText(conv.Quote, nil, notebook.ConversionStylePlain, "")
		masked := maskWord(cleaned, definition.Expression, definition.Definition, "")
		contexts = append(contexts, ReverseContext{
			Context:       cleaned,
			MaskedContext: masked,
		})
	}
	return contexts
}

// reverseSeriesDue decides reverse-quiz eligibility from ONLY the reverse
// track — the single rule every reverse loader (story, flashcard, definitions)
// shares so the two SR tracks can never cross (learning-history-invariants L2).
//
// Once a word has ANY reverse history its reverse SR interval is authoritative:
// a not-due reverse word is never re-asked and a recent FORWARD review never
// makes it look due for reverse. A word with no reverse history yet is gated by
// `studied`: a learned word becomes due for its first reverse pass, otherwise
// the includeUnstudied toggle decides.
//
// Bug it fixes: the story/flashcard gates keyed "studied" off the FORWARD track
// (HasFreeformAnswer / HasAnyCorrectAnswer), so a word answered correctly only
// in reverse (no forward answer) fell through to `return includeUnstudied` and,
// with the toggle on, was re-asked in reverse even inside its reverse interval —
// ignoring reverse_logs[0] entirely.
func reverseSeriesDue(expr notebook.LearningHistoryExpression, includeUnstudied, studied bool) bool {
	if len(expr.ReverseLogs) > 0 {
		return expr.NeedsReverseReview()
	}
	if studied {
		return true
	}
	return includeUnstudied
}

// needsReverseReview reports whether a story word should appear in the
// reverse quiz. includeUnstudied mirrors the standard-quiz toggle: words
// that haven't cleared the freeform/correct prerequisite (or have no
// history at all) are included when it's true; studied words still
// respect their reverse SR interval either way.
func needsReverseReview(
	learningHistories []notebook.LearningHistory,
	storyTitle, sceneTitle string,
	definition *notebook.Note,
	includeUnstudied bool,
) bool {
	for _, h := range learningHistories {
		if h.Metadata.Title != storyTitle {
			continue
		}

		for _, scene := range h.Scenes {
			if scene.Metadata.Title != sceneTitle {
				continue
			}

			for _, expr := range scene.Expressions {
				if expr.Expression != definition.Expression && expr.Expression != definition.Definition {
					continue
				}

				// Words must be answered in freeform first AND have at least one
				// correct answer before becoming eligible for reverse quiz —
				// unless the user opted into unstudied words. Once the word has
				// reverse history, its reverse SR interval is authoritative
				// regardless of the forward gate (reverseSeriesDue).
				return reverseSeriesDue(expr, includeUnstudied, expr.HasFreeformAnswer() && expr.HasAnyCorrectAnswer())
			}
		}
	}
	return includeUnstudied
}

func needsReverseFlashcardReview(
	learningHistories []notebook.LearningHistory,
	flashcardTitle string,
	card *notebook.Note,
	includeUnstudied bool,
) bool {
	for _, h := range learningHistories {
		if !h.CoversTitle(flashcardTitle) {
			continue
		}

		for _, expr := range h.Expressions {
			if expr.Expression != card.Expression && expr.Expression != card.Definition {
				continue
			}

			// Words must be answered in freeform first AND have at least one
			// correct answer before becoming eligible for reverse quiz — unless
			// the user opted into unstudied words. Once the word has reverse
			// history, its reverse SR interval is authoritative regardless of the
			// forward gate (reverseSeriesDue).
			return reverseSeriesDue(expr, includeUnstudied, expr.HasFreeformAnswer() && expr.HasAnyCorrectAnswer())
		}
	}
	return includeUnstudied
}

// GradeReverseAnswer grades a reverse quiz answer (user guesses the word from meaning/context).
// userID selects whose LLM credential backs the grade (resolved per call).
func (s *Service) GradeReverseAnswer(ctx context.Context, userID int64, card ReverseCard, answer string, responseTimeMs int64) (GradeResult, error) {
	// An empty / whitespace-only answer is a miss — grade it wrong
	// deterministically without the LLM (mirrors GradeGrammarBlank), the
	// "unanswered → incorrect" path (quiz-ui-invariants U1). Without this a blank
	// reverse answer was sent to ValidateWordForm, which could classify it correct.
	if strings.TrimSpace(answer) == "" {
		return emptyAnswerGrade(answer), nil
	}
	// An answer that is certainly right (or a certain misspelling) is settled
	// without the LLM — e.g. the exact form the example sentence blanked.
	if result, ok := matchReverseAnswer(card.AcceptedForms, answer, responseTimeMs); ok {
		return result, nil
	}
	var contextStr string
	if len(card.Contexts) > 0 {
		contextStr = card.Contexts[0].Context
	}

	ctx, cancel := context.WithTimeout(ctx, interactiveGradeTimeout)
	defer cancel()
	client, err := s.clientResolver.ResolveClient(ctx, userID)
	if err != nil {
		return GradeResult{}, err
	}
	validation, err := client.ValidateWordForm(ctx, inference.ValidateWordFormRequest{
		Expected:       card.Expression,
		AcceptedForms:  card.AcceptedForms,
		UserAnswer:     answer,
		Meaning:        card.Meaning,
		Context:        contextStr,
		ResponseTimeMs: responseTimeMs,
	})
	if err != nil {
		return GradeResult{}, fmt.Errorf("failed to validate word: %w", err)
	}

	return reverseGradeResult(validation, answer, responseTimeMs, inference.DescribeGrader(client)), nil
}

// reverseGradeResult turns the reverse grader's classification of answer into
// a GradeResult: only "same_word" is correct. Shared by the single-answer and
// batched reverse graders.
func reverseGradeResult(v inference.ValidateWordFormResponse, answer string, responseTimeMs int64, grader inference.GraderInfo) GradeResult {
	correct := v.Classification == inference.ClassificationSameWord
	return GradeResult{
		Correct:        correct,
		Reason:         v.Reason,
		Quality:        reverseQuality(correct, responseTimeMs),
		Classification: string(v.Classification),
		Grading: Grading{
			Answer: answer, By: learning.GradedByModel, Correct: correct,
			Classification: string(v.Classification), Reason: v.Reason, Grader: grader,
		},
	}
}

// synonymAcceptedQuality is the SRS quality used when an answer is a synonym
// of the expected word and the user has accepted it on retry. It is saved with
// a correct status ("understood"), and a correct answer graded below 3 is a
// HOLD for both interval calculators (notebook.isHeldAnswer): the word keeps
// its current interval (the first step when it has none). So a synonym-only
// answer neither advances the word like an exact-match answer (3-5) nor lapses
// it like a wrong one.
const synonymAcceptedQuality = 2

// AcceptSynonymOnRetry applies the Meaning → Word retry rule to a graded retry
// answer: after the learner was asked again for the exact word, an answer the
// grader still calls a synonym is accepted as correct, with a quality that
// holds the word's interval (synonymAcceptedQuality). Any other result is
// returned unchanged.
func AcceptSynonymOnRetry(result GradeResult) GradeResult {
	if result.Classification != string(inference.ClassificationSynonym) {
		return result
	}
	result.Correct = true
	result.Quality = synonymAcceptedQuality
	return result
}

// reverseQuality is the SRS quality for a graded reverse answer: 1 when wrong,
// otherwise faster answers score higher. Shared by the single-answer and
// batched reverse graders so both assign identical quality.
func reverseQuality(correct bool, responseTimeMs int64) int {
	if !correct {
		return 1
	}
	switch {
	case responseTimeMs < 3000:
		return 5
	case responseTimeMs < 10000:
		return 4
	default:
		return 3
	}
}

// emptyAnswerGrade is the deterministic wrong result for an empty /
// whitespace-only answer (see GradeReverseAnswer / GradeNotebookAnswer): the
// miss is recorded without any LLM call (quiz-ui-invariants U1).
func emptyAnswerGrade(answer string) GradeResult {
	const reason = "No answer provided."
	return GradeResult{
		Correct: false, Reason: reason, Quality: int(notebook.QualityWrong),
		Grading: Grading{Answer: answer, By: learning.GradedByEmptyAnswer, Reason: reason},
	}
}

// GradeReverseAnswerBatch grades several reverse answers with a SINGLE LLM call
// (ValidateWordFormBatch) instead of one call per answer — the fix for the
// batch-submit 429 burst. Empty answers and answers matchReverseAnswer settles
// are graded deterministically and never reach the model. Results are returned
// in the same order as the inputs, with the same per-item semantics
// (classification, correctness, quality) as GradeReverseAnswer. The three slices must be the same length.
//
// It returns inference.ErrMalformedResponse (wrapped) when the batched response
// is unusable (unparseable or wrong-length) so the caller can fall back to
// per-item grading; a transport failure (network / 429) is returned as-is so
// the caller does NOT re-issue N calls and re-trigger the rate limit.
func (s *Service) GradeReverseAnswerBatch(ctx context.Context, userID int64, cards []ReverseCard, answers []string, responseTimes []int64) ([]GradeResult, error) {
	results := make([]GradeResult, len(cards))
	reqs := make([]inference.ValidateWordFormRequest, 0, len(cards))
	reqIdx := make([]int, 0, len(cards))
	for i := range cards {
		if strings.TrimSpace(answers[i]) == "" {
			results[i] = emptyAnswerGrade(answers[i])
			continue
		}
		if result, ok := matchReverseAnswer(cards[i].AcceptedForms, answers[i], responseTimes[i]); ok {
			results[i] = result
			continue
		}
		var contextStr string
		if len(cards[i].Contexts) > 0 {
			contextStr = cards[i].Contexts[0].Context
		}
		reqs = append(reqs, inference.ValidateWordFormRequest{
			Expected:       cards[i].Expression,
			AcceptedForms:  cards[i].AcceptedForms,
			UserAnswer:     answers[i],
			Meaning:        cards[i].Meaning,
			Context:        contextStr,
			ResponseTimeMs: responseTimes[i],
		})
		reqIdx = append(reqIdx, i)
	}
	if len(reqs) == 0 {
		return results, nil
	}

	client, err := s.clientResolver.ResolveClient(ctx, userID)
	if err != nil {
		return nil, err
	}
	validations, err := client.ValidateWordFormBatch(ctx, reqs)
	if err != nil {
		return nil, fmt.Errorf("failed to validate words: %w", err)
	}
	grader := inference.DescribeGrader(client)
	if len(validations) != len(reqs) {
		return nil, fmt.Errorf("reverse batch grade got %d results for %d answers: %w", len(validations), len(reqs), inference.ErrMalformedResponse)
	}
	// Map each result back to its request by the echoed Index, NOT by slice
	// position — some models (e.g. Gemini) return the array out of order, and
	// grading by position would silently score every answer against the wrong
	// word. The indices must be exactly the set 0..len(reqs)-1, each once; if
	// not, the batch is unusable and we signal ErrMalformedResponse so the
	// caller falls back to the proven per-item path.
	seen := make([]bool, len(reqs))
	for _, v := range validations {
		if v.Index < 0 || v.Index >= len(reqs) || seen[v.Index] {
			return nil, fmt.Errorf("reverse batch grade returned invalid/duplicate index %d for %d answers: %w", v.Index, len(reqs), inference.ErrMalformedResponse)
		}
		seen[v.Index] = true
		i := reqIdx[v.Index]
		results[i] = reverseGradeResult(v, answers[i], responseTimes[i], grader)
	}
	return results, nil
}

// GradeNotebookAnswerBatch grades several standard (recognition) answers with a
// SINGLE AnswerMeanings call for all of them, instead of one call per answer.
// AnswerMeanings is already a multi-expression API, so this simply packs every
// answered card into one request and maps each answer back to its card by the
// echoed expression (NOT by array position — some models reorder the array).
// Empty answers are graded deterministically without the model. Same ordering
// and per-item semantics as GradeNotebookAnswer. Returns inference.ErrMalformedResponse
// (wrapped) on a wrong-length or unmatchable response so the caller can fall
// back to per-item grading.
func (s *Service) GradeNotebookAnswerBatch(ctx context.Context, userID int64, cards []Card, answers []string, responseTimes []int64) ([]GradeResult, error) {
	results := make([]GradeResult, len(cards))
	exprs := make([]inference.Expression, 0, len(cards))
	reqIdx := make([]int, 0, len(cards))
	for i := range cards {
		if strings.TrimSpace(answers[i]) == "" {
			results[i] = emptyAnswerGrade(answers[i])
			continue
		}
		exprs = append(exprs, inference.Expression{
			Expression:        cards[i].Entry,
			Meaning:           answers[i],
			ReferenceMeaning:  cards[i].referenceMeaning(),
			Contexts:          cards[i].Contexts,
			IsExpressionInput: false,
			ResponseTimeMs:    responseTimes[i],
		})
		reqIdx = append(reqIdx, i)
	}
	if len(exprs) == 0 {
		return results, nil
	}

	client, err := s.clientResolver.ResolveClient(ctx, userID)
	if err != nil {
		return nil, err
	}
	resp, err := client.AnswerMeanings(ctx, inference.AnswerMeaningsRequest{Expressions: exprs})
	if err != nil {
		return nil, fmt.Errorf("failed to grade answers: %w", err)
	}
	grader := inference.DescribeGrader(client)
	if len(resp.Answers) != len(exprs) {
		return nil, fmt.Errorf("notebook batch grade got %d answers for %d expressions: %w", len(resp.Answers), len(exprs), inference.ErrMalformedResponse)
	}
	// Map each answer back to its request by matching the echoed expression, NOT
	// by slice position — some models (e.g. Gemini) return the array out of
	// order, and grading by position would silently score every answer against
	// the wrong word. Build a per-expression FIFO queue of request indices (in
	// request order, so duplicate expressions resolve deterministically); each
	// answer pops the next index for its expression. Any unknown/extra
	// expression, or a request index left unfilled, means the batch cannot be
	// cleanly matched → ErrMalformedResponse so the caller falls back to the
	// proven per-item path.
	byExpr := make(map[string][]int, len(exprs))
	for k, e := range exprs {
		key := normalizeExpression(e.Expression)
		byExpr[key] = append(byExpr[key], reqIdx[k])
	}
	filled := 0
	for _, ans := range resp.Answers {
		key := normalizeExpression(ans.Expression)
		queue := byExpr[key]
		if len(queue) == 0 {
			return nil, fmt.Errorf("notebook batch grade returned unmatched expression %q for %d answers: %w", ans.Expression, len(exprs), inference.ErrMalformedResponse)
		}
		i := queue[0]
		byExpr[key] = queue[1:]
		results[i] = meaningGradeResult(ans, answers[i], cards[i].referenceMeaning(), grader)
		filled++
	}
	if filled != len(exprs) {
		return nil, fmt.Errorf("notebook batch grade filled %d of %d expressions: %w", filled, len(exprs), inference.ErrMalformedResponse)
	}
	return results, nil
}

// normalizeExpression canonicalizes an expression for matching a batch grade
// result back to its request: trim surrounding whitespace and lowercase, so
// trivial formatting differences in the model's echoed expression still match.
func normalizeExpression(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// SaveReverseResult updates learning history via the repository.
// Same head-redirection as SaveResult; see SaveResult for details.
func (s *Service) SaveReverseResult(ctx context.Context, userID int64, card ReverseCard, result GradeResult, responseTimeMs int64) error {
	_, err := s.SaveReverseResultInfo(ctx, userID, card, result, responseTimeMs)
	return err
}

// SaveReverseResultInfo is SaveReverseResult that also returns the attempt it
// persisted (see SaveResultInfo).
func (s *Service) SaveReverseResultInfo(ctx context.Context, userID int64, card ReverseCard, result GradeResult, responseTimeMs int64) (SavedAttempt, error) {
	status := "misunderstood"
	if result.Correct {
		status = "understood"
	}
	senseID, expression, originalExpression := reverseCardSeriesKey(card)
	log := &learning.LearningLog{
		UserID: userID,
		Status: status, LearnedAt: time.Now(), Quality: result.Quality,
		ResponseTimeMs: int(responseTimeMs), QuizType: string(notebook.QuizTypeReverse),
		SourceNotebookID: card.NotebookName, NotebookName: card.NotebookName,
		StoryTitle: card.StoryTitle, SceneTitle: card.SceneTitle,
		Expression: expression, OriginalExpression: originalExpression, SenseID: senseID,
		IsCorrect: result.Correct, LearningNotesDir: s.notebooksConfig.LearningNotesDirectory,
	}
	intervalDays, err := s.nextIntervalDays(ctx, userID, card.NotebookName, senseID, notebook.QuizTypeReverse, result.Correct, result.Quality, responseTimeMs, log.LearnedAt, expression, originalExpression)
	if err != nil {
		return SavedAttempt{}, fmt.Errorf("schedule learning log for %q: %w", card.NotebookName, err)
	}
	log.IntervalDays = intervalDays
	if err := s.learningRepository.Create(ctx, log); err != nil {
		return SavedAttempt{}, fmt.Errorf("save learning log for %q: %w", card.NotebookName, err)
	}
	s.recordAnswerGrade(ctx, reverseAnswerGrade(userID, card, result, log.ID))
	return savedAttempt(log), nil
}

// reverseCardSeriesKey is the key a ReverseCard's learning-log series is
// written (SaveReverseResultInfo) and read (reverseCardSeriesState) under — the
// reverse twin of cardSeriesKey. A concept card is redirected to the head's
// expression, resolved by name (learning-history invariant L2).
func reverseCardSeriesKey(card ReverseCard) (senseID, expression, originalExpression string) {
	if card.ConceptHead != "" {
		return "", card.ConceptHead, card.ConceptHead
	}
	expression, originalExpression = canonicalNoteSurface(card.Expression, card.AltForm)
	return card.ID, expression, originalExpression
}

// FreeformCard represents a freeform quiz card (user inputs word + meaning).
type FreeformCard struct {
	ID                 string // stable source-entry identity (Note.ID); "" for legacy
	NotebookName       string
	StoryTitle         string
	SceneTitle         string
	Expression         string // canonical form (Definition if set, otherwise Expression)
	OriginalExpression string // text form as it appears in the story (Note.Expression)
	Meaning            string
	Contexts           []inference.Context
	// Examples are the word's own usage sentences from the note's `examples:`
	// (definitions / flashcard words), each with an optional Highlight naming the
	// exact surface form to mask in the reverse direction. Unlike Contexts (story
	// scene prose), a plain definitions entry carries its sentences HERE — so the
	// Relearn example/context helpers draw from both Contexts and Examples, and a
	// definitions word shows a usage sentence like it does in the normal quiz.
	Examples   []Example
	WordDetail WordDetail
	Images     []string
	// Literal is the etymology literal gloss stored in the word's free-text
	// note field (Note.Note) — e.g. `de "down" + facere = "made down"`. Carried
	// so the etymology-origin Relearn feedback can show it, mirroring the quiz.
	Literal string
	// ConceptHead, when non-empty, names the concept head this card maps
	// to. SaveFreeformResult writes the log under the head so per-member
	// freeform answers (e.g. typing "misanthropist") consolidate into
	// the head's history row that MergeConcepts established.
	ConceptHead string
}

// LoadAllWords loads all words from all notebooks for freeform quiz.
func (s *Service) LoadAllWords(userID int64) ([]FreeformCard, error) {
	reader, err := s.newReader()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize notebook reader: %w", err)
	}

	// LoadAllWords reads notebooks straight from the on-disk reader (not only
	// via the history map), so it must apply the visibility predicate itself or
	// a private notebook's words would enter the "all notebooks" freeform pool —
	// and, since LoadRelearnPool builds its origin families from LoadAllWords,
	// the Relearn pool too (auth Phase 3).
	visible, err := s.visibleNotebooks(userID)
	if err != nil {
		return nil, fmt.Errorf("resolve notebook visibility: %w", err)
	}
	// Every word the user can see: load those notebooks together.
	if err := reader.PreloadMatching(visible); err != nil {
		return nil, err
	}

	storyIndexes := reader.GetStoryIndexes()
	flashcardIndexes := reader.GetFlashcardIndexes()
	originMap := buildOriginMap(reader)

	// The loaders below consult histories only to drop words excluded from the
	// freeform quiz, so read every notebook's skip state in ONE load, without
	// learning logs, instead of a full history read per notebook.
	skipStateIDs := make([]string, 0, len(storyIndexes)+len(flashcardIndexes))
	for id := range storyIndexes {
		skipStateIDs = append(skipStateIDs, id)
	}
	for id := range flashcardIndexes {
		skipStateIDs = append(skipStateIDs, id)
	}
	skipStateIDs = append(skipStateIDs, reader.GetDefinitionsBookIDs()...)
	skipStates, err := s.loadSkipStateForNotebooks(userID, skipStateIDs...)
	if err != nil {
		return nil, fmt.Errorf("failed to load skip state: %w", err)
	}

	var cards []FreeformCard

	for notebookID := range storyIndexes {
		if !visible(notebookID) {
			continue
		}
		words, err := loadStoryWords(reader, notebookID, originMap, skipStates[notebookID])
		if err != nil {
			continue
		}
		cards = append(cards, words...)
	}

	for notebookID := range flashcardIndexes {
		if !visible(notebookID) {
			continue
		}
		words, err := loadFlashcardWords(reader, notebookID, originMap, skipStates[notebookID])
		if err != nil {
			continue
		}
		cards = append(cards, words...)
	}

	// Also load from definitions-only books (their skip state is in skipStates).
	for _, nbID := range reader.GetDefinitionsBookIDs() {
		if !visible(nbID) {
			continue
		}
		// A story merges its definitions into its scenes; a flashcard notebook's
		// definitions family is words of its own (composite notebook).
		if _, isStory := storyIndexes[nbID]; isStory {
			continue
		}
		defWords := loadDefinitionWords(reader, nbID, originMap, skipStates)
		cards = append(cards, defWords...)
	}

	// Etymology-notebook embedded words: origin-bearing definitions that live
	// INSIDE a dedicated etymology notebook (config etymology_directories).
	// Before this they were surfaced on the etymology browse page but never
	// loaded as quiz cards, so they were neither quizzable as ordinary
	// vocabulary nor groupable by origin in Relearn. Load them as ordinary
	// FreeformCards so they flow through the SAME paths as every other word
	// (the freeform quiz here, and the relearn vocab index, which is built from
	// LoadAllWords).
	//
	// Canonical-dedup rule (learning-history-invariants L1/L4 — exactly one log
	// series per word): a story / flashcard / definitions entry ALWAYS wins. An
	// etymology-notebook copy is added ONLY when no other loader already
	// provides that expression, deduped case-insensitively on the canonical
	// expression. So a word embedded in an etymology notebook AND present in a
	// definitions/story/flashcard book keeps a single canonical card, and
	// therefore a single learning-log series.
	cards = appendEtymologyNotebookWords(reader, cards, originMap, visible)

	return cards, nil
}

// appendEtymologyNotebookWords adds each etymology-notebook embedded,
// origin-bearing definition to cards, unless another loader already provided a
// card for the same canonical expression (see the dedup rule in LoadAllWords).
//
// When another loader DID provide the word but that canonical card carries no
// origin_parts of its own (e.g. a plain definitions/story/flashcard entry for a
// word whose etymology lives only in the etymology notebook), the etymology
// copy's resolved origin is MERGED onto the canonical card rather than dropped.
// The origin is metadata that selects the word's one log series, never a second
// series (learning-history-invariants L1/L4), so enriching the canonical card
// keeps a single card while letting a miss enter the ETYMOLOGY_ORIGIN grouping
// branch in LoadRelearnPool. Without this, the canonical card stays origin-less,
// primaryOriginPart is false, and the word shows as a plain (recognition OR
// reverse) card instead of folding into its origin family card.
// visible gates each etymology-notebook def by its source notebook id (auth
// Phase 3): an embedded word from a private etymology notebook the user doesn't
// own must not enter the freeform/relearn pool. A hidden def is also NOT merged
// onto an existing card, so it can neither add words nor enrich origins.
func appendEtymologyNotebookWords(reader *notebook.Reader, cards []FreeformCard, originMap map[string]notebook.EtymologyOrigin, visible notebook.VisibilityPredicate) []FreeformCard {
	// byExpr maps each canonical/original expression to the indices of the
	// existing cards that carry it, so a duplicate etymology def can enrich them.
	byExpr := make(map[string][]int, len(cards))
	for i, c := range cards {
		for _, e := range []string{c.Expression, c.OriginalExpression} {
			if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
				byExpr[e] = append(byExpr[e], i)
			}
		}
	}

	// Words from a private etymology notebook the user can't see are skipped
	// before the notebook is even read, so a hidden def can neither add a word
	// nor enrich a visible card's origin.
	for _, def := range reader.ReadEtymologyNotebookDefinitions(visible) {
		// Canonicalize with Definition precedence — the same rule the
		// definitions-book loader uses — so a word present in both a
		// definitions book and an etymology notebook deduplicates.
		expression := def.Expression
		if def.Definition != "" {
			expression = def.Definition
		}
		key := strings.ToLower(strings.TrimSpace(expression))
		if key == "" {
			continue
		}
		// The word's own usage sentences from the etymology note's `examples:`,
		// carried onto the card so it shows an example when quizzed or re-drilled
		// in Relearn — the same as a definitions-book word.
		etymSources := reader.SourceResolver(def.NotebookName, notebook.FamilyEtymology)
		examples := noteExamples(def.Examples, etymSources)
		if existing, ok := byExpr[key]; ok {
			// Another loader already owns this word's canonical series. MERGE the
			// etymology notebook's resolved origin parts onto that card, adding any
			// the inline origin_parts lack — crucially the ROOT. Merging (not just
			// filling when empty) is what keeps origin resolution UNIFIED: a
			// definitions entry that inlined only a declared PREFIX (e.g. `de`) but
			// left the root to the etymology notebook would otherwise resolve to a
			// prefix-only origin and fold under the prefix, while a sibling that
			// inlined the full prefix+root folds under the root — so they scatter
			// into different families and the origin card shows no relatives. After
			// the merge every word that shares the root resolves to it the SAME
			// way, regardless of how completely its origin was declared inline.
			resolved := resolveOriginParts(def.OriginParts, originMap)
			for _, i := range existing {
				cards[i].WordDetail.OriginParts = mergeOriginParts(cards[i].WordDetail.OriginParts, resolved)
				if cards[i].Literal == "" {
					cards[i].Literal = def.Note
				}
				if cards[i].WordDetail.Note == "" {
					cards[i].WordDetail.Note = def.Note
				}
				if len(cards[i].Examples) == 0 && len(examples) > 0 {
					cards[i].Examples = examples
				}
			}
			continue
		}
		byExpr[key] = nil // mark seen so a repeated etymology def doesn't duplicate

		// buildWordDetail resolves origin_parts against originMap so
		// primaryOriginPart returns the origin and the miss enters the existing
		// ETYMOLOGY_ORIGIN grouping branch in LoadRelearnPool.
		//
		// def.NoteID() supplies the stable sense id (learning-history-invariants
		// L2): it flows into FreeformCard.ID, so SaveFreeformResult writes the
		// log under this key AND GetLatestLearnedInfo reads it back under the
		// same key, and the Submit response carries a non-empty sense_id the
		// override RPC can target. Without it these words had ID="" — an empty
		// sense_id — so the feedback's Mark-as-Correct override could not
		// identify the exact record.
		noteID := def.NoteID()
		note := notebook.Note{
			ID:           noteID,
			Expression:   def.Expression,
			Definition:   def.Definition,
			Meaning:      def.Meaning,
			PartOfSpeech: def.PartOfSpeech,
			Note:         def.Note,
			OriginParts:  def.OriginParts,
		}
		cards = append(cards, FreeformCard{
			ID:                 noteID,
			NotebookName:       def.NotebookName,
			StoryTitle:         def.SessionTitle,
			Expression:         expression,
			OriginalExpression: def.Expression,
			Meaning:            def.Meaning,
			Examples:           examples,
			WordDetail:         buildWordDetail(&note, originMap, etymSources),
			Literal:            def.Note,
		})
	}
	return cards
}

// loadStoryWords returns a story notebook's words as freeform cards, dropping
// words excluded from the freeform quiz in histories (the notebook's skip state).
func loadStoryWords(reader *notebook.Reader, notebookID string, originMap map[string]notebook.EtymologyOrigin, histories []notebook.LearningHistory) ([]FreeformCard, error) {
	stories, err := reader.ReadStoryNotebooks(notebookID)
	if err != nil {
		return nil, err
	}

	var cards []FreeformCard
	for _, story := range stories {
		for _, scene := range story.Scenes {
			for _, definition := range scene.Definitions {
				// Skip words marked as skipped from freeform mode
				if isExpressionSkippedInHistory(histories, story.Event, scene.Title, &definition, notebook.QuizTypeFreeform, nil) {
					continue
				}

				expression := definition.Expression
				if definition.Definition != "" {
					expression = definition.Definition
				}

				_, contexts := buildFromConversations(&scene, &definition)

				cards = append(cards, FreeformCard{
					ID:                 definition.ID,
					NotebookName:       notebookID,
					StoryTitle:         story.Event,
					SceneTitle:         scene.Title,
					Expression:         expression,
					OriginalExpression: definition.Expression,
					Meaning:            definition.Meaning,
					Contexts:           contexts,
					WordDetail:         buildWordDetail(&definition, originMap, reader.SourceResolver(notebookID, storySourceFamilies...)),
					Images:             definition.Images,
					Literal:            definition.Note,
				})
			}
		}
	}

	return cards, nil
}

// loadFlashcardWords returns a flashcard notebook's words as freeform cards,
// dropping words excluded from the freeform quiz in histories (the notebook's
// skip state).
func loadFlashcardWords(reader *notebook.Reader, notebookID string, originMap map[string]notebook.EtymologyOrigin, histories []notebook.LearningHistory) ([]FreeformCard, error) {
	notebooks, err := reader.ReadFlashcardNotebooks(notebookID)
	if err != nil {
		return nil, err
	}
	sources := reader.SourceResolver(notebookID, notebook.FamilyFlashcards)

	var cards []FreeformCard
	for _, nb := range notebooks {
		for _, card := range nb.Cards {
			// Skip words marked as skipped from freeform mode
			if isExpressionSkippedInHistory(histories, nb.Title, "", &card, notebook.QuizTypeFreeform, nil) {
				continue
			}

			expression := card.Expression
			if card.Definition != "" {
				expression = card.Definition
			}

			// Contexts feed the grader; Examples carry each sentence's highlight
			// so reverse surfaces (Relearn) can mask the exact surface form.
			var contexts []inference.Context
			for _, ex := range card.Examples {
				contexts = append(contexts, inference.Context{
					Context:             ex.Text,
					ReferenceDefinition: card.Meaning,
				})
			}
			examples := noteExamples(card.Examples, sources)

			cards = append(cards, FreeformCard{
				ID:           card.ID,
				NotebookName: notebookID,
				StoryTitle:   "flashcards",
				SceneTitle:   "",
				Expression:   expression,
				Meaning:      card.Meaning,
				Contexts:     contexts,
				Examples:     examples,
				WordDetail:   buildWordDetail(&card, originMap, sources),
				Images:       card.Images,
				Literal:      card.Note,
			})
		}
	}

	return cards, nil
}

// GradeFreeformAnswer grades a freeform quiz answer (user provides word + meaning).
// GradeFreeformAnswer grades a freeform answer.
// userID selects whose LLM credential backs the grade (resolved per call).
func (s *Service) GradeFreeformAnswer(ctx context.Context, userID int64, word, meaning string, responseTimeMs int64, cards []FreeformCard) (FreeformGradeResult, error) {
	matchingCards := findMatchingCards(cards, word)

	if len(matchingCards) == 0 {
		return FreeformGradeResult{
			Correct: false,
			Word:    word,
			Meaning: meaning,
			Reason:  fmt.Sprintf("Word '%s' not found in any notebook", word),
		}, nil
	}

	client, err := s.clientResolver.ResolveClient(ctx, userID)
	if err != nil {
		return FreeformGradeResult{}, err
	}
	results, err := client.AnswerMeanings(ctx, inference.AnswerMeaningsRequest{
		Expressions: []inference.Expression{
			{
				Expression:        word,
				Meaning:           meaning,
				ReferenceMeaning:  matchingCards[0].Meaning,
				Contexts:          matchingCards[0].Contexts,
				IsExpressionInput: true,
				ResponseTimeMs:    responseTimeMs,
			},
		},
	})
	if err != nil {
		return FreeformGradeResult{}, fmt.Errorf("failed to grade answer: %w", err)
	}

	if len(results.Answers) == 0 {
		return FreeformGradeResult{}, fmt.Errorf("no results returned from inference")
	}

	result := results.Answers[0]
	isCorrect, reason, quality := extractAnswerResult(result)

	// Safety net: the grading model occasionally flags an answer as
	// "self-definition" even though the user's meaning does not contain
	// the expression word at all. Self-definition by definition requires
	// the user to reuse the expression word itself, so if the expression
	// word is absent from the meaning, override the model's verdict.
	if !isCorrect && strings.Contains(strings.ToLower(reason), "self-definition") &&
		!containsExpressionWord(meaning, word) {
		isCorrect = true
		reason = "matches the expected meaning (self-definition reason was overridden: your answer does not contain the expression word)"
		if quality < 3 {
			quality = 3
		}
	}

	var context string
	var notebookName string
	if len(matchingCards) > 0 {
		if len(matchingCards[0].Contexts) > 0 {
			context = matchingCards[0].Contexts[0].Context
		}
		notebookName = matchingCards[0].NotebookName
	}

	// Prefer the notebook's reference meaning over OpenAI's canonical
	// meaning. The notebook is what the user studied, and showing the
	// model's context-derived meaning led to cases where "Expected
	// meaning" and "Reason" described different interpretations.
	expectedMeaning := matchingCards[0].Meaning
	if expectedMeaning == "" {
		expectedMeaning = result.Meaning
	}

	return FreeformGradeResult{
		Correct:      isCorrect,
		Word:         result.Expression,
		Meaning:      expectedMeaning,
		Reason:       reason,
		Context:      context,
		NotebookName: notebookName,
		Quality:      quality,
		MatchedCard:  &matchingCards[0],
	}, nil
}

// FreeformGradeResult holds the outcome of grading a freeform answer.
type FreeformGradeResult struct {
	Correct      bool
	Word         string
	Meaning      string
	Reason       string
	Context      string
	NotebookName string
	Quality      int
	MatchedCard  *FreeformCard
}

// SaveFreeformResult updates learning history via the repository.
// Same head-redirection as SaveResult; see SaveResult for details.
func (s *Service) SaveFreeformResult(ctx context.Context, userID int64, card FreeformCard, result FreeformGradeResult, responseTimeMs int64) error {
	_, err := s.SaveFreeformResultInfo(ctx, userID, card, result, responseTimeMs)
	return err
}

// SaveFreeformResultInfo is SaveFreeformResult that also returns the attempt it
// persisted (see SaveResultInfo).
func (s *Service) SaveFreeformResultInfo(ctx context.Context, userID int64, card FreeformCard, result FreeformGradeResult, responseTimeMs int64) (SavedAttempt, error) {
	status := "misunderstood"
	if result.Correct {
		status = "understood"
	}
	expression, originalExpression := canonicalNoteSurface(card.Expression, card.OriginalExpression)
	senseID := card.ID
	if card.ConceptHead != "" {
		expression = card.ConceptHead
		originalExpression = card.ConceptHead
		senseID = ""
	}
	log := &learning.LearningLog{
		UserID: userID,
		Status: status, LearnedAt: time.Now(), Quality: result.Quality,
		ResponseTimeMs: int(responseTimeMs), QuizType: string(notebook.QuizTypeFreeform),
		SourceNotebookID: card.NotebookName, NotebookName: card.NotebookName,
		StoryTitle: card.StoryTitle, SceneTitle: card.SceneTitle,
		Expression: expression, OriginalExpression: originalExpression, SenseID: senseID,
		IsCorrect: result.Correct, LearningNotesDir: s.notebooksConfig.LearningNotesDirectory,
	}
	intervalDays, err := s.nextIntervalDays(ctx, userID, card.NotebookName, senseID, notebook.QuizTypeFreeform, result.Correct, result.Quality, responseTimeMs, log.LearnedAt, expression, originalExpression)
	if err != nil {
		return SavedAttempt{}, fmt.Errorf("schedule learning log for %q: %w", card.NotebookName, err)
	}
	log.IntervalDays = intervalDays
	if err := s.learningRepository.Create(ctx, log); err != nil {
		return SavedAttempt{}, fmt.Errorf("save learning log for %q: %w", card.NotebookName, err)
	}
	return savedAttempt(log), nil
}

// kindFromIndex returns the kind string for a notebook index.
// Books loaded from books_directories have IsBook=true but an empty Kind field,
// so we fall back to "Books" when IsBook is set.
func kindFromIndex(index notebook.Index) string {
	if index.Kind != "" {
		return index.Kind
	}
	if index.IsBook {
		return "Books"
	}
	return ""
}

// GetFreeformNextReviewDates returns a map of lowercase expression -> next review date ("YYYY-MM-DD").
// Only expressions that are NOT yet due are included; due or never-studied expressions are omitted.
func (s *Service) GetFreeformNextReviewDates(userID int64, cards []FreeformCard) (map[string]string, error) {
	// In test mode, never gate the freeform Submit button on a future review
	// date — the test suite submits the same expression repeatedly across scenarios.
	if s.disableShuffle {
		return map[string]string{}, nil
	}
	// Scope to only the notebooks these cards belong to.
	nbSet := make(map[string]struct{}, len(cards))
	for _, card := range cards {
		nbSet[card.NotebookName] = struct{}{}
	}
	notebookIDs := make([]string, 0, len(nbSet))
	for id := range nbSet {
		notebookIDs = append(notebookIDs, id)
	}
	learningHistories, err := s.loadHistoriesForNotebooks(userID, notebookIDs...)
	if err != nil {
		return nil, fmt.Errorf("failed to load learning histories: %w", err)
	}

	// Track which expressions have at least one due (or never-studied) card.
	// If any card for an expression is due, the expression should be available.
	due := make(map[string]bool)
	result := make(map[string]string)
	for _, card := range cards {
		exprKey := strings.ToLower(card.Expression)
		origKey := strings.ToLower(card.OriginalExpression)

		nextDate := freeformNextReviewDate(learningHistories[card.NotebookName], card)
		if nextDate == "" {
			// This card is due or never studied — mark the expression as due
			due[exprKey] = true
			if origKey != "" {
				due[origKey] = true
			}
		} else if !due[exprKey] {
			// Only record the not-due date if no card for this expression is due
			existing, ok := result[exprKey]
			if !ok || nextDate > existing {
				result[exprKey] = nextDate
			}
			if origKey != "" && !due[origKey] {
				existingOrig, okOrig := result[origKey]
				if !okOrig || nextDate > existingOrig {
					result[origKey] = nextDate
				}
			}
		}
	}
	// Remove any not-due dates for expressions that have at least one due card
	for key := range due {
		delete(result, key)
	}
	return result, nil
}

func freeformNextReviewDate(histories []notebook.LearningHistory, card FreeformCard) string {
	for _, hist := range histories {
		if !hist.CoversTitle(card.StoryTitle) {
			continue
		}
		if hist.Metadata.Type == "flashcard" {
			for _, expr := range hist.Expressions {
				if strings.EqualFold(expr.Expression, card.Expression) {
					return computeNextReviewDate(expr.LearnedLogs)
				}
			}
			continue
		}
		for _, scene := range hist.Scenes {
			if scene.Metadata.Title != card.SceneTitle {
				continue
			}
			for _, expr := range scene.Expressions {
				if strings.EqualFold(expr.Expression, card.Expression) {
					return computeNextReviewDate(expr.LearnedLogs)
				}
			}
		}
	}
	return ""
}

func computeNextReviewDate(logs []notebook.LearningRecord) string {
	if len(logs) == 0 || logs[0].IntervalDays == 0 {
		return ""
	}
	nextDate := logs[0].LearnedAt.AddDate(0, 0, logs[0].IntervalDays)
	if !time.Now().Before(nextDate) {
		return ""
	}
	return nextDate.Format("2006-01-02")
}

func findMatchingCards(cards []FreeformCard, word string) []FreeformCard {
	var matches []FreeformCard
	for _, card := range cards {
		if strings.EqualFold(card.Expression, word) || strings.EqualFold(card.OriginalExpression, word) {
			matches = append(matches, card)
		}
	}
	return matches
}

// GetLatestLearnedInfo returns the learned_at and next_review_date for the latest log
// of a given expression in a specific notebook.
func (s *Service) GetLatestLearnedInfo(userID int64, notebookName, id, expression string, quizType notebook.QuizType) (learnedAt string, nextReviewDate string) {
	learningHistories, err := s.loadHistoriesForNotebooks(userID, notebookName)
	if err != nil {
		return "", ""
	}

	updater := notebook.NewLearningHistoryUpdater(learningHistories[notebookName], s.intervals.DefaultCalculator())
	expr := updater.FindExpressionByID(id, expression)
	if expr == nil {
		return "", ""
	}

	logs := expr.GetLogsForQuizType(quizType)
	if len(logs) == 0 {
		return "", ""
	}

	// Pick the newest attempt by date. The YAML reader stores logs
	// newest-first (prepend on write), but the DB-backed store reconstructs
	// them in id order — so a log written at RUNTIME (highest id) lands LAST,
	// not at [0]. Returning logs[0] there yields an OLD baseline date, which
	// the override RPCs then use to resolve the wrong learning_logs row (the
	// stale baseline instead of the just-answered one), so Mark/Undo operate
	// on the wrong attempt. Selecting by LearnedAt is order-independent across
	// both sources (first-seen wins ties, matching YAML newest-first).
	latest := logs[0]
	for _, l := range logs[1:] {
		if l.LearnedAt.After(latest.LearnedAt.Time) {
			latest = l
		}
	}
	learnedAt = latest.LearnedAt.Format("2006-01-02")
	if latest.IntervalDays > 0 {
		nextReviewDate = latest.LearnedAt.AddDate(0, 0, latest.IntervalDays).Format("2006-01-02")
	}
	return learnedAt, nextReviewDate
}

// isExpressionSkippedInHistory checks whether a note is excluded from the
// given quiz type. Per-type skipping replaced the global skip flag.
// When the note is a concept member, its expression/definition are
// resolved to the head before matching history — the migration folded
// member skip timestamps into the head, so a direct lookup would miss
// the skip flag and re-surface the word.
func isExpressionSkippedInHistory(histories []notebook.LearningHistory, event, sceneTitle string, def *notebook.Note, quizType notebook.QuizType, conceptHeads map[string]string) bool {
	expr := canonicalDefinitionExpression(def.Expression, conceptHeads)
	defn := canonicalDefinitionExpression(def.Definition, conceptHeads)
	return notebook.IsExpressionSkipped(histories, event, sceneTitle, expr, defn, def.ID, quizType)
}

// definitionsSectionSummaries returns per-session counts for a
// definitions-only book (e.g. a multi-unit vocabulary book). Without this, the
// vocabulary quiz options page showed the book as a single un-expandable
// row even though etymology mode listed every session of the same book.
//
// Sessions are ordered by `order` — the session keys in the sequence their
// notebooks are declared in the book's index.yml (see
// notebook.Reader.GetDefinitionsSessionOrder) — so users see them in document
// order. This is the authoritative order: titles like "UNIT ONE .. UNIT
// FIFTEEN" carry no trailing integer, so sorting them any other way scrambles
// them (UNIT EIGHT, UNIT ELEVEN, UNIT FIFTEEN, UNIT FIVE, ...). Any title in
// `defs` NOT covered by `order` (e.g. a standalone definition file loaded
// without an index.yml) is appended afterwards via the trailing-integer /
// lexical fallback ("Session 2" before "Session 10", then alphabetical).
func definitionsSectionSummaries(
	defs map[string]map[string][]notebook.Note,
	order []string,
	histories []notebook.LearningHistory,
	includeUnstudied bool,
	conceptHeads map[string]string,
) []NotebookSectionSummary {
	if len(defs) == 0 {
		return nil
	}
	titles := make([]string, 0, len(defs))
	seen := make(map[string]bool)
	// Index-declared order first (deduped), keeping only titles present in defs.
	for _, title := range order {
		if _, ok := defs[title]; !ok {
			continue
		}
		if seen[title] {
			continue
		}
		seen[title] = true
		titles = append(titles, title)
	}
	// Leftover titles not covered by the index order fall back to the
	// numeric-then-lexical sort.
	leftover := make([]string, 0, len(defs))
	for title := range defs {
		if seen[title] {
			continue
		}
		leftover = append(leftover, title)
	}
	sort.Slice(leftover, func(i, j int) bool {
		ni, oki := trailingInt(leftover[i])
		nj, okj := trailingInt(leftover[j])
		if oki && okj {
			if ni != nj {
				return ni < nj
			}
		} else if oki != okj {
			return oki
		}
		return leftover[i] < leftover[j]
	})
	titles = append(titles, leftover...)
	var sections []NotebookSectionSummary
	for _, title := range titles {
		one := map[string]map[string][]notebook.Note{title: defs[title]}
		standardKeys := definitionNoteKeys(one, histories, false, includeUnstudied, conceptHeads)
		reverseKeys := definitionNoteKeys(one, histories, true, includeUnstudied, conceptHeads)
		sections = append(sections, NotebookSectionSummary{
			Title:                title,
			ReviewCount:          len(standardKeys),
			ReverseReviewCount:   len(reverseKeys),
			CombinedReviewCount:  countUnion(standardKeys, reverseKeys),
			SentenceReviewCounts: sentenceReviewCounts(definitionSentenceKeys(one, histories, conceptHeads), standardKeys, reverseKeys),
		})
	}
	return sections
}

// trailingInt extracts a trailing integer from s. "Session 12" → (12,
// true); "intro" → (0, false). Used by definitionsSectionSummaries to
// order session titles numerically rather than lexically.
func trailingInt(s string) (int, bool) {
	i := len(s)
	for i > 0 {
		c := s[i-1]
		if c < '0' || c > '9' {
			break
		}
		i--
	}
	if i == len(s) {
		return 0, false
	}
	n := 0
	for _, c := range s[i:] {
		n = n*10 + int(c-'0')
	}
	return n, true
}

// definitionNoteKeys returns the lowercased expression of every note in a
// definitions-only book that needs review for the given direction (the badge
// count is its size). Both standard and reverse honour includeUnstudied (the start-page toggle passes through to whichever
// quiz the user is about to start). The count goes through
// shouldIncludeDefinition so the badge stays in lockstep with what
// loadDefinitionCards / loadDefinitionReverseCards actually return —
// previously this function skipped the per-type SkippedAt gate the
// loaders apply, so the badge over-counted any word the user had
// excluded from that quiz mode.
func definitionNoteKeys(defs map[string]map[string][]notebook.Note, histories []notebook.LearningHistory, isReverse, includeUnstudied bool, conceptHeads map[string]string) map[string]struct{} {
	quizType := notebook.QuizTypeNotebook
	if isReverse {
		quizType = notebook.QuizTypeReverse
	}
	// Dedupe by concept so the badge reflects what the quiz actually
	// surfaces (one card per concept) rather than counting head+members
	// independently. The first head-or-member encountered for a concept
	// triggers shouldIncludeDefinition; subsequent ones are skipped.
	seenConcept := make(map[string]bool)
	// Dedupe by surface entry too: the card loaders fold homographs (two
	// senses sharing a spelling, e.g. financial "bank" vs river "bank")
	// into one card via deduplicateCards (keyed by lowercased Entry). The
	// badge must match what is served — "display = reality" — so an entry
	// counted once here mirrors the single card the loader emits. Without
	// this, a notebook with homographs shows a badge larger than the cards
	// it serves (count=2, loaded=1), breaking the count==loaded invariant.
	seenEntry := make(map[string]struct{})
	for storyTitle, sceneDefs := range defs {
		for sceneTitle, notes := range sceneDefs {
			for i := range notes {
				note := &notes[i]
				if note.Meaning == "" {
					continue
				}
				if _, isConceptExpr := conceptHeads[note.Expression]; isConceptExpr {
					canonical := canonicalDefinitionExpression(note.Expression, conceptHeads)
					conceptKey := storyTitle + "|" + sceneTitle + "|" + canonical
					if seenConcept[conceptKey] {
						continue
					}
					seenConcept[conceptKey] = true
				}
				if shouldIncludeDefinition(histories, storyTitle, sceneTitle, note, includeUnstudied, quizType, conceptHeads) {
					seenEntry[strings.ToLower(note.Expression)] = struct{}{}
				}
			}
		}
	}
	return seenEntry
}

// shouldIncludeDefinition is the single source of truth for whether a
// definitions-only-book note appears in the standard or reverse vocab
// quiz (and is counted in the start-page badge). Returning true means
// the note appears in BOTH the badge count and the corresponding
// LoadCards / LoadReverseCards result; false means it appears in
// neither. Freeform has its own simpler rule (no SR gate) and stays in
// loadDefinitionWords.
//
// quizType picks the per-type SkippedAt slot and the SR direction:
//
//	QuizTypeNotebook → standard (needsDefinitionReview)
//	QuizTypeReverse  → reverse  (needsDefinitionReverseReview)
//
// includeUnstudied threads through to the SR helpers exactly as the
// loaders pass it — never-seen and not-yet-cleared words become
// eligible when the toggle is on, but words still inside their SR
// interval stay excluded.
func shouldIncludeDefinition(
	histories []notebook.LearningHistory,
	storyTitle, sceneTitle string,
	note *notebook.Note,
	includeUnstudied bool,
	quizType notebook.QuizType,
	conceptHeads map[string]string,
) bool {
	if isExpressionSkippedInHistory(histories, storyTitle, sceneTitle, note, quizType, conceptHeads) {
		return false
	}
	if quizType == notebook.QuizTypeReverse {
		return needsDefinitionReverseReview(histories, storyTitle, sceneTitle, note, includeUnstudied, conceptHeads)
	}
	return needsDefinitionReview(histories, storyTitle, sceneTitle, note, includeUnstudied, conceptHeads)
}

// loadDefinitionCards loads standard quiz cards from definitions-only books.
//
// Per-kind concept handling:
//
//	family       — one card per concept, sourced from the head's own
//	               note row (head expression + head's meaning). Non-head
//	               member notes are skipped entirely so the prompt and
//	               the answer can never refer to different forms with
//	               different meanings (cardiology / "the medical
//	               specialty …" rather than the cardiologist row's
//	               meaning slipping in).
//	synonym /    — display-only groupings: each member's note becomes
//	antonym /     its own card with its own meaning. ConceptMembers is
//	visualization populated for the Family-chip UI, but ConceptHead is
//	               left empty so SaveResult writes under the member
//	               (no SR consolidation under the head).
func loadDefinitionCards(reader *notebook.Reader, bookID string, learningHistories map[string][]notebook.LearningHistory, originMap map[string]notebook.EtymologyOrigin, sectionFilter []string, includeUnstudied bool) []Card {
	defs, ok := reader.GetDefinitionsNotesByTitle(bookID)
	if !ok {
		return nil
	}
	conceptHeads, byHead := reader.GetDefinitionsBookConceptInfo(bookID)
	byMember := reader.GetDefinitionsBookConceptByMember(bookID)
	sources := reader.SourceResolver(bookID, notebook.FamilyDefinitions)

	var cards []Card
	seenFamily := make(map[string]bool)
	for storyTitle, sceneDefs := range defs {
		if !inSectionFilter(sectionFilter, storyTitle) {
			continue
		}
		for sceneTitle, notes := range sceneDefs {
			for _, note := range notes {
				if note.Meaning == "" {
					continue
				}
				// Family member that isn't the head: skip — the head's
				// own note carries the canonical (expression, meaning)
				// pair this concept should surface.
				if head, ok := conceptHeads[note.Expression]; ok && head != note.Expression {
					continue
				}
				// Family head: dedupe (multiple sessions could redeclare
				// the same head; the loader keeps the first occurrence).
				if info, ok := byHead[note.Expression]; ok && info.ConsolidatesSR() {
					key := bookID + "|" + note.Expression
					if seenFamily[key] {
						continue
					}
					seenFamily[key] = true
				}
				if !shouldIncludeDefinition(learningHistories[bookID], storyTitle, sceneTitle, &note, includeUnstudied, notebook.QuizTypeNotebook, conceptHeads) {
					continue
				}
				entry := note.Definition
				originalEntry := ""
				if entry == "" {
					entry = note.Expression
				} else {
					originalEntry = note.Expression
				}
				// Mirror loadFlashcardCards: surface each entry's example
				// sentences so definitions-book / etymology-derived words
				// show their examples in the standard quiz.
				examples := noteExamples(note.Examples, sources)
				card := Card{
					ID:            note.ID,
					NotebookName:  bookID,
					StoryTitle:    storyTitle,
					SceneTitle:    sceneTitle,
					Entry:         entry,
					OriginalEntry: originalEntry,
					Meaning:       note.Meaning,
					Examples:      examples,
					WordDetail:    buildWordDetail(&note, originMap, sources),
				}
				// Decorate via byMember so non-head members of non-family
				// concepts still get ConceptMembers / ConceptMeaning for
				// the Family-chip display. Only family concepts set
				// ConceptHead, which is what gates SR consolidation.
				if info, ok := byMember[note.Expression]; ok {
					card.ConceptMeaning = info.Meaning
					card.ConceptMembers = info.Members
					if info.ConsolidatesSR() {
						card.ConceptHead = info.Head
					}
				}
				cards = append(cards, card)
			}
		}
	}
	return cards
}

// loadDefinitionReverseCards loads reverse quiz cards from definitions-only books.
// Per-kind handling mirrors loadDefinitionCards: family concepts emit
// one card sourced from the head's own note (so the prompt-meaning and
// the expected expression always match); non-family concepts emit
// per-member cards with the member's own meaning, ConceptMembers
// populated for display, and ConceptHead left empty so saves stay on
// the member.
func loadDefinitionReverseCards(reader *notebook.Reader, bookID string, learningHistories map[string][]notebook.LearningHistory, originMap map[string]notebook.EtymologyOrigin, sectionFilter []string, includeUnstudied bool) []ReverseCard {
	defs, ok := reader.GetDefinitionsNotesByTitle(bookID)
	if !ok {
		return nil
	}
	conceptHeads, byHead := reader.GetDefinitionsBookConceptInfo(bookID)
	byMember := reader.GetDefinitionsBookConceptByMember(bookID)

	var cards []ReverseCard
	seenFamily := make(map[string]bool)
	for storyTitle, sceneDefs := range defs {
		if !inSectionFilter(sectionFilter, storyTitle) {
			continue
		}
		for sceneTitle, notes := range sceneDefs {
			for _, note := range notes {
				if note.Meaning == "" {
					continue
				}
				if head, ok := conceptHeads[note.Expression]; ok && head != note.Expression {
					continue
				}
				if info, ok := byHead[note.Expression]; ok && info.ConsolidatesSR() {
					key := bookID + "|" + note.Expression
					if seenFamily[key] {
						continue
					}
					seenFamily[key] = true
				}
				if !shouldIncludeDefinition(learningHistories[bookID], storyTitle, sceneTitle, &note, includeUnstudied, notebook.QuizTypeReverse, conceptHeads) {
					continue
				}
				expression := note.Expression
				altForm := ""
				if note.Definition != "" {
					expression = note.Definition
					altForm = note.Expression
				}
				// Mirror loadFlashcardReverseCards: build masked example
				// contexts so a definitions-book word behaves like a
				// flashcard word in reverse mode (same expression/definition
				// masking).
				var contexts []ReverseContext
				for _, ex := range note.Examples {
					// Show the example only if masking actually hid the answer; an
					// inflected surface form the lemma can't whole-word match is only
					// shown when a highlight names it, otherwise it is dropped so the
					// reverse hint never reveals the answer.
					if rc, ok := reverseHintContext(ex.Text, note.Expression, note.Definition, ex.Highlight); ok {
						contexts = append(contexts, rc)
					}
				}
				card := ReverseCard{
					ID:           note.ID,
					NotebookName: bookID,
					StoryTitle:   storyTitle,
					SceneTitle:   sceneTitle,
					Meaning:      note.Meaning,
					Contexts:     contexts,
					Expression:   expression,
					AltForm:      altForm,
					WordDetail:   buildWordDetail(&note, originMap, reader.SourceResolver(bookID, notebook.FamilyDefinitions)),
				}
				if info, ok := byMember[note.Expression]; ok {
					card.ConceptMeaning = info.Meaning
					card.ConceptMembers = info.Members
					if info.ConsolidatesSR() {
						card.ConceptHead = info.Head
					}
				}
				cards = append(cards, card)
			}
		}
	}
	return cards
}

// loadDefinitionWords loads freeform cards from definitions-only books.
// Words skipped from freeform mode are excluded; the gate matches the
// story-side path's behaviour at line 1317.
//
// Concept members keep their own card here (freeform asks the user to
// type a specific form, so all members remain answerable), but the
// resulting cards carry ConceptHead so SaveFreeformResult records the
// outcome under the head.
func loadDefinitionWords(reader *notebook.Reader, bookID string, originMap map[string]notebook.EtymologyOrigin, learningHistories map[string][]notebook.LearningHistory) []FreeformCard {
	defs, ok := reader.GetDefinitionsNotesByTitle(bookID)
	if !ok {
		return nil
	}
	conceptHeads, _ := reader.GetDefinitionsBookConceptInfo(bookID)
	sources := reader.SourceResolver(bookID, notebook.FamilyDefinitions)

	histories := learningHistories[bookID]
	var cards []FreeformCard
	for storyTitle, sceneDefs := range defs {
		for sceneTitle, notes := range sceneDefs {
			for _, note := range notes {
				if note.Meaning == "" {
					continue
				}
				if isExpressionSkippedInHistory(histories, storyTitle, sceneTitle, &note, notebook.QuizTypeFreeform, conceptHeads) {
					continue
				}
				expression := note.Expression
				if note.Definition != "" {
					expression = note.Definition
				}
				// A definitions entry carries its usage sentences in `examples:`
				// (not story scene prose), so surface them on the card — this is
				// what lets Relearn show a definitions word's example, masked while
				// asking (reverse) and full in feedback, like the normal quiz.
				examples := noteExamples(note.Examples, sources)
				card := FreeformCard{
					ID:                 note.ID,
					NotebookName:       bookID,
					StoryTitle:         storyTitle,
					SceneTitle:         sceneTitle,
					Expression:         expression,
					OriginalExpression: note.Expression,
					Meaning:            note.Meaning,
					Examples:           examples,
					WordDetail:         buildWordDetail(&note, originMap, sources),
					Literal:            note.Note,
				}
				if head, ok := conceptHeads[note.Expression]; ok && head != "" {
					card.ConceptHead = head
				}
				cards = append(cards, card)
			}
		}
	}
	return cards
}

// needsDefinitionReview checks if a definition note needs forward quiz review.
// Mirrors needsReverseReview's eligibility gate: a word must have been
// freeform-answered first AND have at least one correct answer before it
// appears in standard quiz. Without the has-correct-answer gate, a word
// the user only freeform-failed would still be served by the standard
// quiz even with "Include unstudied" off.
// needsDefinitionReview reports whether a definitions-book word should
// appear in the standard quiz. Without includeUnstudied, a word is
// eligible only after it's been freeform-answered, has a correct answer,
// AND its SR interval has elapsed — never-seen words are excluded.
//
// includeUnstudied mirrors the story/flashcard "Include unstudied words"
// behaviour for definitions books: never-seen words (no matching history)
// and words that haven't cleared the freeform/correct gate are included.
// Words that ARE studied still respect their SR interval (so the toggle
// adds unstudied words without re-surfacing words you've recently
// answered). Before this, definitions books ignored the toggle entirely
// and the standard quiz only ever loaded the freeform-cleared, due
// subset — e.g. ~30 words for a book with hundreds of unstudied entries.
func needsDefinitionReview(
	histories []notebook.LearningHistory,
	storyTitle, sceneTitle string,
	note *notebook.Note,
	includeUnstudied bool,
	conceptHeads map[string]string,
) bool {
	// Resolve concept members to their head. MergeConcepts folded
	// per-member learning history rows into the head, so a lookup keyed
	// by the member's own expression would miss the head's row and the
	// function would fall through to `return includeUnstudied` — making
	// the member look pristine forever even after the head has been
	// answered correctly.
	primary := canonicalDefinitionExpression(note.Expression, conceptHeads)
	secondary := canonicalDefinitionExpression(note.Definition, conceptHeads)
	for _, h := range histories {
		if h.Metadata.Title != storyTitle {
			continue
		}
		for _, scene := range h.Scenes {
			if scene.Metadata.Title != sceneTitle {
				continue
			}
			for _, expr := range scene.Expressions {
				if expr.Expression != primary && (secondary == "" || expr.Expression != secondary) {
					continue
				}
				// Once a word has any correct answer (in any direction),
				// it counts as "studied" and the SR interval alone decides
				// whether to show it. The includeUnstudied toggle only
				// gates pristine words — it must NOT bypass SR for words
				// the user has already gotten right, even when they got
				// them right in a different mode (e.g. egotist answered
				// correctly in standard/reverse but never in freeform).
				if expr.HasAnyCorrectAnswerInAnyDirection() {
					return expr.NeedsForwardReview()
				}
				return includeUnstudied
			}
		}
	}
	// No history for this word at all → pristine; include only when the
	// toggle is on.
	return includeUnstudied
}

// needsDefinitionReverseReview checks if a definition note needs reverse quiz review.
func needsDefinitionReverseReview(
	histories []notebook.LearningHistory,
	storyTitle, sceneTitle string,
	note *notebook.Note,
	includeUnstudied bool,
	conceptHeads map[string]string,
) bool {
	primary := canonicalDefinitionExpression(note.Expression, conceptHeads)
	secondary := canonicalDefinitionExpression(note.Definition, conceptHeads)
	for _, h := range histories {
		if h.Metadata.Title != storyTitle {
			continue
		}
		for _, scene := range h.Scenes {
			if scene.Metadata.Title != sceneTitle {
				continue
			}
			for _, expr := range scene.Expressions {
				if expr.Expression != primary && (secondary == "" || expr.Expression != secondary) {
					continue
				}
				// Same studied/unstudied split as needsDefinitionReview: a correct
				// answer in ANY direction means SR governs; includeUnstudied only
				// gates pristine words. Reverse eligibility is decided from the
				// reverse track alone (reverseSeriesDue), so a recent forward
				// review never re-asks a not-due reverse word.
				return reverseSeriesDue(expr, includeUnstudied, expr.HasAnyCorrectAnswerInAnyDirection())
			}
		}
	}
	return includeUnstudied
}
