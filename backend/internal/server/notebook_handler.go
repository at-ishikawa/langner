// Package server provides Connect RPC handlers for the quiz service.
package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"log/slog"

	"connectrpc.com/connect"
	"github.com/jmoiron/sqlx"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/gen-protos/api/v1/apiv1connect"
	"github.com/at-ishikawa/langner/internal/assets"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/dictionary"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/gutenberg"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/pdf"
)

// NotebookHandler implements the NotebookServiceHandler interface.
type NotebookHandler struct {
	apiv1connect.UnimplementedNotebookServiceHandler
	notebooksConfig  config.NotebooksConfig
	templatesConfig  config.TemplatesConfig
	dictionaryReader *dictionary.Reader
	clientResolver   inference.ClientResolver
	noteRepository   notebook.NoteRepository
	// historyStore, when set, is the DB-backed READ side for learning history.
	// The Learn page's status / next-review / exclusion badges then resolve
	// from the database instead of re-parsing the on-disk learning_notes YAML,
	// which is frozen at runtime once a database is configured. Nil in
	// YAML-only mode, in which case loadHistories reads the YAML files.
	historyStore learning.HistoryStore
	// aclRepo, when set (DB mode), resolves notebook public/private visibility
	// (auth Phase 3). GetNotebookDetail / GetEtymologyNotebook / ExportNotebookPDF
	// hard-reject a notebook the requesting user can't see with CodeNotFound (a
	// 404 that doesn't disclose the notebook exists). Nil in YAML-only / no-DB
	// dev, where every notebook is visible.
	aclRepo notebook.NotebookVisibility
	// db + store back PushNotebook / PullNotebook / ListMyNotebooks /
	// DeleteNotebook / ImportBook; content is where every read RPC reads
	// notebooks from (the Postgres content tables).
	db         *sqlx.DB
	store      *notebook.NotebookStore
	content    notebook.ContentLoader
	dictionary notebook.DictionarySource
	// userDefsRepo is the per-user private registration store (Gutenberg books
	// feature). RegisterDefinition/DeleteDefinition write it; GetNotebookDetail
	// overlays the caller's rows onto the shared book's scenes; LookupWord reads
	// cross-user suggestions from it. Nil in YAML-only / no-DB dev, where
	// RegisterDefinition falls back to the YAML note repository.
	userDefsRepo *notebook.UserDefinitionsRepository
	// bookHTTPClient is the (injectable) HTTP client gutenberg Search/Fetch use.
	// Nil falls back to a default client with a timeout; tests inject a fake.
	bookHTTPClient gutenberg.HTTPClient
}

// SetBookDeps installs the per-user definitions store and the Gutenberg HTTP
// client (DB mode). Called from bootstrap once the database is connected; a nil
// userDefsRepo keeps RegisterDefinition on the YAML note repository.
func (h *NotebookHandler) SetBookDeps(userDefsRepo *notebook.UserDefinitionsRepository, bookHTTPClient gutenberg.HTTPClient) {
	h.userDefsRepo = userDefsRepo
	h.bookHTTPClient = bookHTTPClient
}

// SetNotebookACL installs the notebook visibility resolver (auth Phase 3).
// Called from bootstrap once the database is connected; nil keeps every
// notebook visible (YAML-only / no-DB dev).
func (h *NotebookHandler) SetNotebookACL(aclRepo notebook.NotebookVisibility) {
	h.aclRepo = aclRepo
}

// ensureNotebookVisible returns CodeNotFound when the notebook is hidden from
// userID (a private notebook they don't own). A hidden notebook is treated
// exactly like a non-existent one so the response never discloses its
// existence. No ACL repo (YAML-only / no-DB dev) means every notebook is
// visible.
func (h *NotebookHandler) ensureNotebookVisible(ctx context.Context, userID int64, notebookID string) error {
	if h.aclRepo == nil {
		return nil
	}
	visible, err := h.aclRepo.VisibleNotebookIDs(ctx, userID)
	if err != nil {
		return connect.NewError(connect.CodeInternal, fmt.Errorf("resolve notebook visibility: %w", err))
	}
	if !visible(notebookID) {
		return connect.NewError(connect.CodeNotFound, fmt.Errorf("notebook %s not found", notebookID))
	}
	return nil
}

// SetHistoryStore installs the DB-backed learning-history read store so the
// Learn page reads from the database. Called from bootstrap once the database
// is connected; nil keeps the on-disk YAML fallback.
func (h *NotebookHandler) SetHistoryStore(store learning.HistoryStore) {
	h.historyStore = store
}

// loadHistoriesForNotebooks returns histories for ONLY the given notebooks —
// the scoped read the per-notebook Learn page uses so viewing one notebook
// doesn't pull the whole learning history over the wire (mirrors
// quiz.Service.loadHistoriesForNotebooks). userID scopes the read to one
// account's learning history (auth Phase 2), threaded from the request context
// by the handler via auth.UserIDFromContext.
func (h *NotebookHandler) loadHistoriesForNotebooks(userID int64, notebookIDs ...string) (map[string][]notebook.LearningHistory, error) {
	if h.historyStore != nil {
		return h.historyStore.LoadForNotebooks(context.Background(), notebookIDs, userID)
	}
	all, err := notebook.NewLearningHistories(h.notebooksConfig.LearningNotesDirectory)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]notebook.LearningHistory, len(notebookIDs))
	for _, id := range notebookIDs {
		if hh, ok := all[id]; ok {
			out[id] = hh
		}
	}
	return out, nil
}

// NewNotebookHandler creates a new NotebookHandler.
// noteRepo is optional; pass nil when DB is not configured.
func NewNotebookHandler(notebooksConfig config.NotebooksConfig, templatesConfig config.TemplatesConfig, dictionaryReader *dictionary.Reader, clientResolver inference.ClientResolver, noteRepo notebook.NoteRepository) *NotebookHandler {
	return &NotebookHandler{
		notebooksConfig:  notebooksConfig,
		templatesConfig:  templatesConfig,
		dictionaryReader: dictionaryReader,
		clientResolver:   clientResolver,
		noteRepository:   noteRepo,
	}
}

// SetPushDeps installs the notebook store PushNotebook / PullNotebook /
// ListMyNotebooks / DeleteNotebook / ImportBook write and read.
func (h *NotebookHandler) SetPushDeps(db *sqlx.DB, store *notebook.NotebookStore) {
	h.db = db
	h.store = store
}

// SetContent installs where the read RPCs read notebooks from, and the stored
// dictionary their words resolve through.
func (h *NotebookHandler) SetContent(content notebook.ContentLoader, dictionary notebook.DictionarySource) {
	h.content = content
	h.dictionary = dictionary
}

// newReader returns a Reader over the stored notebooks; each notebook's content
// is loaded only when a request reads it.
func (h *NotebookHandler) newReader() (*notebook.Reader, error) {
	if h.content == nil {
		return nil, fmt.Errorf("notebook content is not configured")
	}
	return notebook.NewContentReader(context.Background(), h.content, h.dictionary)
}

func (h *NotebookHandler) loadLearningHistory(userID int64, notebookID string) ([]notebook.LearningHistory, error) {
	histories, err := h.loadHistoriesForNotebooks(userID, notebookID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load learning histories: %w", err))
	}
	return histories[notebookID], nil
}

func convertLogsToProto(logs []notebook.LearningRecord) []*apiv1.LearningLogEntry {
	entries := make([]*apiv1.LearningLogEntry, 0, len(logs))
	for _, log := range logs {
		entries = append(entries, &apiv1.LearningLogEntry{
			Status:         string(log.Status),
			LearnedAt:      log.LearnedAt.Format("2006-01-02"),
			Quality:        int32(log.Quality),
			ResponseTimeMs: log.ResponseTimeMs,
			QuizType:       log.QuizType,
			IntervalDays:   int32(log.IntervalDays),
		})
	}
	return entries
}

// GetNotebookDetail returns the detailed contents of a notebook.
func (h *NotebookHandler) GetNotebookDetail(
	ctx context.Context,
	req *connect.Request[apiv1.GetNotebookDetailRequest],
) (*connect.Response[apiv1.GetNotebookDetailResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}

	notebookID := req.Msg.GetNotebookId()
	userID, _ := auth.UserIDFromContext(ctx)

	if err := h.ensureNotebookVisible(ctx, userID, notebookID); err != nil {
		return nil, err
	}

	reader, err := h.newReader()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create notebook reader: %w", err))
	}

	learningHistory, err := h.loadLearningHistory(userID, notebookID)
	if err != nil {
		return nil, err
	}

	noteIDByExpr := h.loadNoteIDsForNotebook(ctx, notebookID)

	storyNotebooks, notebookPaths, err := reader.ReadStoryNotebooksWithPaths(notebookID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return h.getFlashcardNotebookDetail(notebookID, reader, learningHistory, noteIDByExpr)
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("read story notebooks: %w", err))
	}

	// Overlay the requesting user's PRIVATE registered highlights onto the
	// shared book's scenes (additive, never replacing content-declared defs) so
	// the reader bolds them and shows their status — scoped to this user only.
	storyNotebooks = h.overlayUserDefinitions(ctx, userID, notebookID, storyNotebooks, notebookPaths)

	indexName := notebookID
	if idx, ok := reader.GetStoryIndexes()[notebookID]; ok {
		indexName = idx.Name
	}

	// Concept lookup for this notebook: empty when the book has no
	// concepts: declarations. byExpression maps each member to its head;
	// byHead carries the umbrella meaning + ordered member list so the
	// frontend can render one card per concept with shared skip controls.
	conceptByExpression, conceptByHead := reader.GetDefinitionsBookConceptInfo(notebookID)

	// A story's scenes carry its own words plus the definitions merged into
	// them, so a reference resolves against either family's sources.
	storyFamilies := []string{notebook.FamilyStories, notebook.FamilyBooks, notebook.FamilyJournals, notebook.FamilyDefinitions}
	sources := reader.SourceResolver(notebookID, storyFamilies...)

	var totalWordCount int32
	var stories []*apiv1.StoryEntry
	for _, nb := range storyNotebooks {
		var scenes []*apiv1.StoryScene
		for _, scene := range nb.Scenes {
			var definitions []*apiv1.NotebookWord
			for _, def := range scene.Definitions {
				var logs []notebook.LearningRecord
				for _, hist := range learningHistory {
					if l := hist.GetLogs(nb.Event, scene.Title, def); len(l) > 0 {
						logs = l
					}
				}

				_ = def.SetDetails(reader.Dictionary(), "")
				info := h.findLearningInfoFull(learningHistory, nb.Event, scene.Title, def)
				info.noteID = noteIDForDef(noteIDByExpr, def)

				conceptHead, conceptMembers, conceptMeaning := lookupConceptForWord(def, conceptByExpression, conceptByHead)

				definitions = append(definitions, &apiv1.NotebookWord{
					Expression:       def.Expression,
					Definition:       def.Definition,
					Meaning:          def.Meaning,
					PartOfSpeech:     def.PartOfSpeech,
					Pronunciation:    def.Pronunciation,
					Examples:         def.Examples.Texts(),
					Synonyms:         def.Synonyms,
					Antonyms:         def.Antonyms,
					LearningStatus:   string(info.status),
					LearnedLogs:      convertLogsToProto(logs),
					NextReviewDate:   info.nextReviewDate,
					Origin:           def.Origin,
					IsSkipped:        info.isSkipped,
					SkippedQuizTypes: info.skippedTypes,
					NoteId:           info.noteID,
					ConceptHead:      conceptHead,
					ConceptMembers:   conceptMembers,
					ConceptMeaning:   conceptMeaning,
					ExampleDetails:   exampleDetailsToProto(sources, def.Examples),
					FieldSources:     fieldSourcesToProto(sources, def.Sources),
				})
				totalWordCount++
			}

			var conversations []*apiv1.Conversation
			for _, conv := range scene.Conversations {
				conversations = append(conversations, &apiv1.Conversation{
					Speaker: conv.Speaker,
					Quote:   conv.Quote,
				})
			}

			scenes = append(scenes, &apiv1.StoryScene{
				Title:         scene.Title,
				Conversations: conversations,
				Definitions:   definitions,
				Statements:    scene.Statements,
			})
		}

		stories = append(stories, &apiv1.StoryEntry{
			Event: nb.Event,
			Metadata: &apiv1.StoryMetadata{
				Series:  nb.Metadata.Series,
				Season:  int32(nb.Metadata.Season),
				Episode: int32(nb.Metadata.Episode),
			},
			Date:   nb.Date.Format("2006-01-02"),
			Scenes: scenes,
		})
	}

	license := reader.NotebookLicense(notebookID, storyFamilies...)
	return connect.NewResponse(&apiv1.GetNotebookDetailResponse{
		NotebookId:     notebookID,
		Name:           indexName,
		Stories:        stories,
		TotalWordCount: totalWordCount,
		License:        license.License,
		LicenseUrl:     license.LicenseURL,
		Sources:        notebookSourcesToProto(license.Sources),
	}), nil
}

// getFlashcardNotebookDetail handles GetNotebookDetail for flashcard notebooks.
// If no flashcard notebook matches, it falls through to definitions-only books
// (e.g. vocabulary books under definitions/books/<id>/) before returning 404.
func (h *NotebookHandler) getFlashcardNotebookDetail(
	notebookID string,
	reader *notebook.Reader,
	learningHistory []notebook.LearningHistory,
	noteIDByExpr map[string]int64,
) (*connect.Response[apiv1.GetNotebookDetailResponse], error) {
	flashcardNotebooks, err := reader.ReadFlashcardNotebooks(notebookID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return h.getDefinitionsBookDetail(notebookID, reader, learningHistory, noteIDByExpr)
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("read flashcard notebooks: %w", err))
	}

	indexName := notebookID
	if idx, ok := reader.GetFlashcardIndexes()[notebookID]; ok {
		indexName = idx.Name
	}
	sources := reader.SourceResolver(notebookID, notebook.FamilyFlashcards)

	var totalWordCount int32
	var stories []*apiv1.StoryEntry
	for _, nb := range flashcardNotebooks {
		var definitions []*apiv1.NotebookWord
		for _, card := range nb.Cards {
			var logs []notebook.LearningRecord
			for _, hist := range learningHistory {
				if l := hist.GetLogs(nb.Title, "", card); len(l) > 0 {
					logs = l
				}
			}

			_ = card.SetDetails(reader.Dictionary(), "")
			info := h.findLearningInfoFull(learningHistory, nb.Title, "", card)
			info.noteID = noteIDForDef(noteIDByExpr, card)

			definitions = append(definitions, &apiv1.NotebookWord{
				Expression:       card.Expression,
				Definition:       card.Definition,
				Meaning:          card.Meaning,
				PartOfSpeech:     card.PartOfSpeech,
				Pronunciation:    card.Pronunciation,
				Examples:         card.Examples.Texts(),
				Synonyms:         card.Synonyms,
				Antonyms:         card.Antonyms,
				LearningStatus:   string(info.status),
				LearnedLogs:      convertLogsToProto(logs),
				NextReviewDate:   info.nextReviewDate,
				Origin:           card.Origin,
				IsSkipped:        info.isSkipped,
				SkippedQuizTypes: info.skippedTypes,
				NoteId:           info.noteID,
				ExampleDetails:   exampleDetailsToProto(sources, card.Examples),
				FieldSources:     fieldSourcesToProto(sources, card.Sources),
			})
			totalWordCount++
		}

		stories = append(stories, &apiv1.StoryEntry{
			Event: nb.Title,
			Scenes: []*apiv1.StoryScene{
				{
					Definitions: definitions,
				},
			},
		})
	}

	// A composite notebook's definitions family follows its flashcards, each
	// word attributed against its own family's sources.
	defStories, defCount := h.definitionsBookStories(notebookID, reader, learningHistory, noteIDByExpr)
	stories = append(stories, defStories...)
	totalWordCount += defCount

	license := reader.NotebookLicense(notebookID, notebook.FamilyFlashcards, notebook.FamilyDefinitions)
	return connect.NewResponse(&apiv1.GetNotebookDetailResponse{
		NotebookId:     notebookID,
		Name:           indexName,
		Stories:        stories,
		TotalWordCount: totalWordCount,
		License:        license.License,
		LicenseUrl:     license.LicenseURL,
		Sources:        notebookSourcesToProto(license.Sources),
	}), nil
}

// getDefinitionsBookDetail handles GetNotebookDetail for definitions-only
// vocabulary books (e.g. Word Power Made Easy) that aren't loaded as story
// or flashcard notebooks. The book's source YAML preserves session titles
// and per-scene titles, so each Definitions entry surfaces as a StoryEntry
// (one per session/title) with nested scenes carrying the original scene
// titles (e.g. "tele (far)") and their expressions.
func (h *NotebookHandler) getDefinitionsBookDetail(
	notebookID string,
	reader *notebook.Reader,
	learningHistory []notebook.LearningHistory,
	noteIDByExpr map[string]int64,
) (*connect.Response[apiv1.GetNotebookDetailResponse], error) {
	if _, ok := reader.GetDefinitionsBook(notebookID); !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("notebook %s not found", notebookID))
	}
	stories, totalWordCount := h.definitionsBookStories(notebookID, reader, learningHistory, noteIDByExpr)

	license := reader.NotebookLicense(notebookID, notebook.FamilyDefinitions)
	return connect.NewResponse(&apiv1.GetNotebookDetailResponse{
		NotebookId:     notebookID,
		Name:           notebookID,
		Stories:        stories,
		TotalWordCount: totalWordCount,
		License:        license.License,
		LicenseUrl:     license.LicenseURL,
		Sources:        notebookSourcesToProto(license.Sources),
	}), nil
}

// definitionsBookStories renders a notebook's definitions family as stories
// (one per session, with its scenes). Empty when the notebook has none.
func (h *NotebookHandler) definitionsBookStories(
	notebookID string,
	reader *notebook.Reader,
	learningHistory []notebook.LearningHistory,
	noteIDByExpr map[string]int64,
) ([]*apiv1.StoryEntry, int32) {
	bookDefs, _ := reader.GetDefinitionsBook(notebookID)
	conceptByExpression, conceptByHead := reader.GetDefinitionsBookConceptInfo(notebookID)
	sources := reader.SourceResolver(notebookID, notebook.FamilyDefinitions)

	var totalWordCount int32
	var stories []*apiv1.StoryEntry
	for _, def := range bookDefs {
		event := def.Metadata.Title
		if event == "" {
			event = def.Metadata.Notebook
		}
		if event == "" {
			continue
		}

		var scenes []*apiv1.StoryScene
		for _, scene := range def.Scenes {
			var definitions []*apiv1.NotebookWord
			for i := range scene.Expressions {
				note := scene.Expressions[i]
				_ = note.SetDetails(reader.Dictionary(), "")
				info := h.findLearningInfoFull(learningHistory, event, scene.Metadata.Title, note)
				info.noteID = noteIDForDef(noteIDByExpr, note)

				var logs []notebook.LearningRecord
				for _, hist := range learningHistory {
					if l := hist.GetLogs(event, scene.Metadata.Title, note); len(l) > 0 {
						logs = l
					}
				}

				conceptHead, conceptMembers, conceptMeaning := lookupConceptForWord(note, conceptByExpression, conceptByHead)

				definitions = append(definitions, &apiv1.NotebookWord{
					Expression:       note.Expression,
					Definition:       note.Definition,
					Meaning:          note.Meaning,
					PartOfSpeech:     note.PartOfSpeech,
					Pronunciation:    note.Pronunciation,
					Examples:         note.Examples.Texts(),
					Synonyms:         note.Synonyms,
					Antonyms:         note.Antonyms,
					LearningStatus:   string(info.status),
					LearnedLogs:      convertLogsToProto(logs),
					NextReviewDate:   info.nextReviewDate,
					Origin:           note.Origin,
					IsSkipped:        info.isSkipped,
					SkippedQuizTypes: info.skippedTypes,
					NoteId:           info.noteID,
					ConceptHead:      conceptHead,
					ConceptMembers:   conceptMembers,
					ConceptMeaning:   conceptMeaning,
					ExampleDetails:   exampleDetailsToProto(sources, note.Examples),
					FieldSources:     fieldSourcesToProto(sources, note.Sources),
				})
				totalWordCount++
			}
			scenes = append(scenes, &apiv1.StoryScene{
				Title:       scene.Metadata.Title,
				Definitions: definitions,
			})
		}

		stories = append(stories, &apiv1.StoryEntry{
			Event:  event,
			Date:   def.Metadata.Date.Format("2006-01-02"),
			Scenes: scenes,
		})
	}
	return stories, totalWordCount
}

// learningInfo holds learning status details for a definition.
type learningInfo struct {
	status         notebook.LearnedStatus
	nextReviewDate string
	// isSkipped is true when the expression is excluded from at least one
	// quiz type. Used for the simple "is anything skipped" badge.
	isSkipped bool
	// skippedTypes lists the quiz type strings the expression is excluded
	// from, for per-type badge rendering on the notebook detail page.
	skippedTypes []string
	// noteID is the DB primary key of this expression's note row, used by
	// the notebook detail page to call SkipWord/ResumeWord. Zero when the
	// DB hasn't been populated.
	noteID int64
}

// loadNoteIDsForNotebook returns a map of lowercase expression -> note ID
// for every note linked to notebookID via notebook_notes. Returns an empty
// map if the DB is not configured or the lookup fails — the caller then
// emits zero note IDs and the frontend hides the skip controls.
func (h *NotebookHandler) loadNoteIDsForNotebook(ctx context.Context, notebookID string) map[string]int64 {
	out := make(map[string]int64)
	if h.noteRepository == nil {
		return out
	}
	notes, err := h.noteRepository.FindAll(ctx)
	if err != nil {
		return out
	}
	for _, n := range notes {
		linked := false
		for _, nn := range n.NotebookNotes {
			if nn.NotebookID == notebookID {
				linked = true
				break
			}
		}
		if !linked {
			continue
		}
		if k := strings.ToLower(strings.TrimSpace(n.Usage)); k != "" {
			out[k] = n.ID
		}
		if k := strings.ToLower(strings.TrimSpace(n.Entry)); k != "" {
			out[k] = n.ID
		}
	}
	return out
}

// noteIDForDef looks up the DB note ID for a definition. Tries Expression
// first, then Definition (some entries are keyed by definition text). Zero
// when not found.
func noteIDForDef(byExpr map[string]int64, def notebook.Note) int64 {
	if id, ok := byExpr[strings.ToLower(strings.TrimSpace(def.Expression))]; ok {
		return id
	}
	if id, ok := byExpr[strings.ToLower(strings.TrimSpace(def.Definition))]; ok {
		return id
	}
	return 0
}

// lookupConceptForWord returns the concept context for a definition, or
// empty values when the word isn't a concept member. byExpression maps each
// member expression to its head; byHead carries the umbrella meaning + the
// ordered member list. Falls back to Definition when Expression doesn't
// match (some entries use the dictionary form as the canonical name).
func lookupConceptForWord(
	def notebook.Note,
	byExpression map[string]string,
	byHead map[string]notebook.DefinitionConceptInfo,
) (head string, members []string, meaning string) {
	if len(byExpression) == 0 {
		return "", nil, ""
	}
	h, ok := byExpression[def.Expression]
	if !ok && def.Definition != "" {
		h, ok = byExpression[def.Definition]
	}
	if !ok {
		return "", nil, ""
	}
	info := byHead[h]
	return h, append([]string(nil), info.Members...), info.Meaning
}

// findLearningInfoFull returns full learning info including skip status.
func (h *NotebookHandler) findLearningInfoFull(
	learningHistory []notebook.LearningHistory,
	event, sceneTitle string,
	def notebook.Note,
) learningInfo {
	matchesExpr := func(expr notebook.LearningHistoryExpression) bool {
		return expr.Expression == def.Expression || expr.Expression == def.Definition
	}
	extractInfo := func(expr notebook.LearningHistoryExpression) learningInfo {
		var nextReview string
		if len(expr.LearnedLogs) > 0 {
			if last := expr.LearnedLogs[0]; last.IntervalDays > 0 {
				nextReview = last.LearnedAt.AddDate(0, 0, last.IntervalDays).Format("2006-01-02")
			}
		}
		return learningInfo{
			status:         expr.GetLatestStatus(),
			nextReviewDate: nextReview,
			isSkipped:      expr.SkippedAt.IsSkippedAny(),
			skippedTypes:   expr.SkippedAt.SkippedTypes(),
		}
	}

	for _, hist := range learningHistory {
		if !hist.CoversTitle(event) {
			continue
		}
		for _, scene := range hist.Scenes {
			if scene.Metadata.Title != sceneTitle {
				continue
			}
			for _, expr := range scene.Expressions {
				if matchesExpr(expr) {
					return extractInfo(expr)
				}
			}
		}
		if hist.Metadata.Type == "flashcard" {
			for _, expr := range hist.Expressions {
				if matchesExpr(expr) {
					return extractInfo(expr)
				}
			}
		}
	}
	return learningInfo{status: notebook.LearnedStatusLearning}
}

// ExportNotebookPDF generates a PDF for a notebook and returns its content.
func (h *NotebookHandler) ExportNotebookPDF(
	ctx context.Context,
	req *connect.Request[apiv1.ExportNotebookPDFRequest],
) (*connect.Response[apiv1.ExportNotebookPDFResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}

	notebookID := req.Msg.GetNotebookId()
	userID, _ := auth.UserIDFromContext(ctx)

	if err := h.ensureNotebookVisible(ctx, userID, notebookID); err != nil {
		return nil, err
	}

	reader, err := h.newReader()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create notebook reader: %w", err))
	}

	storyNotebooks, err := reader.ReadStoryNotebooks(notebookID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return nil, connect.NewError(connect.CodeNotFound, err)
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("read story notebooks: %w", err))
	}

	learningHistory, err := h.loadLearningHistory(userID, notebookID)
	if err != nil {
		return nil, err
	}

	preserveOrder := reader.IsBook(notebookID)
	filtered, err := notebook.FilterStoryNotebooks(storyNotebooks, learningHistory, reader.Dictionary(), false, true, false, preserveOrder, notebook.QuizTypeNotebook, true)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("filter story notebooks: %w", err))
	}

	tmpDir, err := os.MkdirTemp("", "langner-pdf-*")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create temp directory: %w", err))
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	mdPath := filepath.Join(tmpDir, notebookID+".md")
	mdFile, err := os.Create(mdPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create temp markdown file: %w", err))
	}
	defer func() { _ = mdFile.Close() }()

	templateData := notebook.ConvertToAssetsStoryTemplate(filtered)
	if err := assets.WriteStoryNotebook(mdFile, h.templatesConfig.StoryNotebookTemplate, templateData); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("write story notebook: %w", err))
	}
	if err := mdFile.Close(); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("close markdown file: %w", err))
	}

	pdfPath, err := pdf.ConvertMarkdownToPDF(mdPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("convert to PDF: %w", err))
	}

	pdfContent, err := os.ReadFile(pdfPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("read PDF file: %w", err))
	}

	return connect.NewResponse(&apiv1.ExportNotebookPDFResponse{
		PdfContent: pdfContent,
		Filename:   notebookID + ".pdf",
	}), nil
}

// LookupWord looks up a word definition using dictionary cache, RapidAPI, or OpenAI.
func (h *NotebookHandler) LookupWord(
	ctx context.Context,
	req *connect.Request[apiv1.LookupWordRequest],
) (*connect.Response[apiv1.LookupWordResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}

	word := req.Msg.GetWord()

	// Shared suggestions: the DISTINCT meanings OTHER users privately saved for
	// this (notebook, word) in the book. Advisory prefill only — a suggestion
	// never enters another user's quiz. Attached to whichever response wins
	// below; the dictionary/AI lookup stays the primary content.
	suggestions := h.lookupSuggestions(ctx, req.Msg.GetNotebookId(), word)

	if h.dictionaryReader != nil {
		resp, err := h.dictionaryReader.Lookup(ctx, word)
		if err != nil {
			slog.Warn("dictionary lookup failed", "word", word, "error", err)
		} else if len(resp.Results) > 0 {
			return connect.NewResponse(withSuggestions(rapidAPIToLookupResponse(word, resp, "dictionary"), suggestions)), nil
		}
	}

	if h.clientResolver != nil {
		userID, _ := auth.UserIDFromContext(ctx)
		// Resolve the AI client from the user's credential. Word lookup is a
		// convenience, not a graded action, so a missing/invalid key degrades
		// gracefully to the dictionary-only response instead of erroring.
		client, resolveErr := h.clientResolver.ResolveClient(ctx, userID)
		if resolveErr != nil {
			slog.Warn("openai word lookup skipped — client unavailable", "word", word, "error", resolveErr)
		} else if aiResp, err := client.LookupWord(ctx, inference.LookupWordRequest{
			Word:    word,
			Context: req.Msg.GetContext(),
		}); err != nil {
			slog.Warn("openai word lookup failed", "word", word, "error", err)
		} else if len(aiResp.Definitions) > 0 {
			var defs []*apiv1.WordDefinition
			for _, d := range aiResp.Definitions {
				defs = append(defs, &apiv1.WordDefinition{
					PartOfSpeech:  d.PartOfSpeech,
					Definition:    d.Definition,
					Pronunciation: d.Pronunciation,
					Examples:      d.Examples,
					Synonyms:      d.Synonyms,
					Antonyms:      d.Antonyms,
					Origin:        d.Origin,
				})
			}
			return connect.NewResponse(withSuggestions(&apiv1.LookupWordResponse{
				Word:        word,
				Definitions: defs,
				Source:      "openai",
			}, suggestions)), nil
		}
	}

	return connect.NewResponse(withSuggestions(&apiv1.LookupWordResponse{Word: word}, suggestions)), nil
}

// lookupSuggestions returns the cross-user meaning suggestions for
// (notebookID, word), or nil when the per-user store isn't configured, the
// notebook id is empty, or the query fails (suggestions are advisory, so a
// failure never breaks the lookup).
func (h *NotebookHandler) lookupSuggestions(ctx context.Context, notebookID, word string) []*apiv1.MeaningSuggestion {
	if h.userDefsRepo == nil || strings.TrimSpace(notebookID) == "" {
		return nil
	}
	rows, err := h.userDefsRepo.Suggestions(ctx, notebookID, word)
	if err != nil {
		slog.Warn("lookup word suggestions failed", "notebook", notebookID, "word", word, "error", err)
		return nil
	}
	out := make([]*apiv1.MeaningSuggestion, 0, len(rows))
	for _, s := range rows {
		out = append(out, &apiv1.MeaningSuggestion{Meaning: s.Meaning, SavedByCount: int32(s.SavedByCount)})
	}
	return out
}

// withSuggestions attaches cross-user suggestions to a lookup response.
func withSuggestions(resp *apiv1.LookupWordResponse, suggestions []*apiv1.MeaningSuggestion) *apiv1.LookupWordResponse {
	resp.Suggestions = suggestions
	return resp
}

func rapidAPIToLookupResponse(word string, resp rapidapi.Response, source string) *apiv1.LookupWordResponse {
	var defs []*apiv1.WordDefinition
	for _, r := range resp.Results {
		defs = append(defs, &apiv1.WordDefinition{
			PartOfSpeech:  r.PartOfSpeech,
			Definition:    r.Definition,
			Examples:      r.Examples,
			Synonyms:      r.Synonyms,
			Pronunciation: resp.Pronunciation.All,
			Origin:        strings.Join(r.Derivation, ", "),
		})
	}
	return &apiv1.LookupWordResponse{
		Word:        word,
		Definitions: defs,
		Source:      source,
	}
}

// GetEtymologyNotebook returns the contents of an etymology notebook.
func (h *NotebookHandler) GetEtymologyNotebook(
	ctx context.Context,
	req *connect.Request[apiv1.GetEtymologyNotebookRequest],
) (*connect.Response[apiv1.GetEtymologyNotebookResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}

	notebookID := req.Msg.GetNotebookId()
	userID, _ := auth.UserIDFromContext(ctx)

	if err := h.ensureNotebookVisible(ctx, userID, notebookID); err != nil {
		return nil, err
	}

	reader, err := h.newReader()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create notebook reader: %w", err))
	}

	origins, err := reader.ReadEtymologyNotebook(notebookID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("etymology notebook %s not found", notebookID))
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("read etymology notebook: %w", err))
	}

	// Learning histories (for the per-word etymology-origin exclusion badge) and
	// a lazily-filled DB note-id cache (so the browse page can call
	// SkipWord/ResumeWord with a stable note_id, exactly like the vocabulary
	// notebook-detail page does off NotebookWord). Both are keyed per notebook
	// because a definition can come from any book. Skip exclusion is read via
	// the SAME key SkipWord wrote (invariant L2).
	// Learning histories are read lazily per referenced notebook and cached,
	// mirroring noteIDsFor below — a definition can come from any book, but only
	// a handful are actually referenced here, so this scopes the read to those
	// instead of loading every notebook's history (and carries no unbounded read).
	historyCache := make(map[string][]notebook.LearningHistory)
	historiesFor := func(nbName string) []notebook.LearningHistory {
		if hs, ok := historyCache[nbName]; ok {
			return hs
		}
		scoped, _ := h.loadHistoriesForNotebooks(userID, nbName)
		hs := scoped[nbName]
		historyCache[nbName] = hs
		return hs
	}
	noteIDCache := make(map[string]map[string]int64)
	noteIDsFor := func(nbName string) map[string]int64 {
		if m, ok := noteIDCache[nbName]; ok {
			return m
		}
		m := h.loadNoteIDsForNotebook(ctx, nbName)
		noteIDCache[nbName] = m
		return m
	}

	// originKey returns the (origin, sessionTitle) tuple used for strict
	// per-sense binding. Two senses of the same origin (e.g. "ana" in Session
	// 13 vs Session 16) have different keys and accumulate separate word
	// counts.
	originKey := func(origin, sessionTitle string) string {
		return strings.ToLower(strings.TrimSpace(origin)) + "\x00" + sessionTitle
	}

	originWordCounts := make(map[string]int)
	originSet := make(map[string]bool)
	originFormsByKey := make(map[string][]notebook.EtymologyOriginForm)
	for _, o := range origins {
		k := originKey(o.Origin, o.SessionTitle)
		originSet[k] = true
		if len(o.Forms) > 0 {
			originFormsByKey[k] = o.Forms
		}
	}

	// addDefinition deduplicates and appends a definition. sessionTitle is
	// the definition's parent metadata.title; under strict mode an empty
	// sessionTitle means the definition cannot bind to any origin's sense
	// and is silently skipped.
	// A definition can come from any notebook; its references resolve against
	// the sources of the family it was read from.
	resolvers := make(map[string]notebook.SourceResolver)
	resolverFor := func(nbName, family string) notebook.SourceResolver {
		key := nbName + "\x00" + family
		r, ok := resolvers[key]
		if !ok {
			r = reader.SourceResolver(nbName, family)
			resolvers[key] = r
		}
		return r
	}

	var definitions []*apiv1.EtymologyDefinition
	seen := make(map[string]bool)
	addDefinition := func(expr, meaning, partOfSpeech, note string, examples notebook.Examples, sourceRefs map[string]string, family string, contexts []string, originParts []notebook.OriginPartRef, nbName, sessionTitle, id string) {
		key := strings.ToLower(expr) + "|" + nbName + "|" + sessionTitle
		if seen[key] {
			return
		}
		seen[key] = true
		if sessionTitle == "" {
			return
		}
		matched := false
		for _, ref := range originParts {
			if originSet[originKey(ref.Origin, sessionTitle)] {
				matched = true
				break
			}
		}
		if !matched {
			return
		}
		var parts []*apiv1.EtymologyOriginPart
		for _, ref := range originParts {
			k := originKey(ref.Origin, sessionTitle)
			var forms []*apiv1.EtymologyOriginForm
			for _, f := range originFormsByKey[k] {
				forms = append(forms, &apiv1.EtymologyOriginForm{
					Form: f.Form,
					Role: f.Role,
					Note: f.Note,
				})
			}
			parts = append(parts, &apiv1.EtymologyOriginPart{
				Origin:   ref.Origin,
				Language: ref.Language,
				FromForm: ref.FromForm,
				Forms:    forms,
			})
			if originSet[k] {
				originWordCounts[k]++
			}
		}
		// Per-word etymology-origin exclusion state for the browse page's
		// Exclude/Resume control. is_skipped is specifically the
		// etymology-origin exclusion; skipped_quiz_types lists every mode the
		// word is excluded from; note_id lets the frontend call
		// SkipWord/ResumeWord directly (zero when the DB isn't populated).
		histories := historiesFor(nbName)
		isSkipped := notebook.IsExpressionExcludedForQuizType(histories, id, notebook.QuizTypeEtymologyOrigin, expr)
		var skippedTypes []string
		if e := notebook.FindExpressionInHistories(histories, id, expr); e != nil {
			skippedTypes = e.SkippedAt.SkippedTypes()
		}
		var noteID int64
		if ids := noteIDsFor(nbName); len(ids) > 0 {
			noteID = ids[strings.ToLower(strings.TrimSpace(expr))]
		}
		sources := resolverFor(nbName, family)
		definitions = append(definitions, &apiv1.EtymologyDefinition{
			Expression:       expr,
			Meaning:          meaning,
			PartOfSpeech:     partOfSpeech,
			Note:             note,
			Examples:         examples.Texts(),
			ExampleDetails:   exampleDetailsToProto(sources, examples),
			FieldSources:     fieldSourcesToProto(sources, sourceRefs),
			Contexts:         contexts,
			OriginParts:      parts,
			NotebookName:     nbName,
			IsSkipped:        isSkipped,
			SkippedQuizTypes: skippedTypes,
			NoteId:           noteID,
		})
	}

	// Story and flashcard definitions don't carry session metadata, so they
	// can't bind to a specific sense under strict mode. They're scanned for
	// future when stories/flashcards adopt session titles.
	for nbID := range reader.GetStoryIndexes() {
		stories, err := reader.ReadStoryNotebooks(nbID)
		if err != nil {
			continue
		}
		for _, story := range stories {
			for _, scene := range story.Scenes {
				for _, def := range scene.Definitions {
					if len(def.OriginParts) == 0 {
						continue
					}
					var contexts []string
					contexts = append(contexts, scene.Statements...)
					for _, conv := range scene.Conversations {
						contexts = append(contexts, conv.Speaker+": "+conv.Quote)
					}
					addDefinition(def.Expression, def.Meaning, def.PartOfSpeech, def.Memo, def.Examples, def.Sources, notebook.FamilyStories, contexts, def.OriginParts, nbID, "", def.ID)
				}
			}
		}
	}

	// Etymology session-embedded definitions carry their parent session's
	// title via SessionTitle (set in Phase 1's reader).
	for _, def := range reader.ReadAllEtymologyDefinitions() {
		if len(def.OriginParts) == 0 {
			continue
		}
		addDefinition(def.GetExpression(), def.Meaning, def.PartOfSpeech, def.Note, nil, def.Sources, notebook.FamilyEtymology, nil, def.OriginParts, def.NotebookName, def.SessionTitle, "")
	}

	for nbID := range reader.GetFlashcardIndexes() {
		notebooks, err := reader.ReadFlashcardNotebooks(nbID)
		if err != nil {
			continue
		}
		for _, nb := range notebooks {
			for _, card := range nb.Cards {
				if len(card.OriginParts) == 0 {
					continue
				}
				addDefinition(card.Expression, card.Meaning, card.PartOfSpeech, card.Memo, card.Examples, card.Sources, notebook.FamilyFlashcards, nil, card.OriginParts, nbID, "", card.ID)
			}
		}
	}

	// Standalone definitions books: the outer map key is the parent
	// metadata.title — the binding key for matching origin senses to
	// the definition's source session.
	// A story merges its definitions into its scenes; a flashcard notebook's
	// definitions family has words of its own (composite notebook).
	storyIndexes := reader.GetStoryIndexes()
	for _, nbID := range reader.GetDefinitionsBookIDs() {
		if _, isStory := storyIndexes[nbID]; isStory {
			continue
		}
		defs, ok := reader.GetDefinitionsNotes(nbID)
		if !ok {
			continue
		}
		for sessionTitle, sceneDefs := range defs {
			for _, notes := range sceneDefs {
				for _, note := range notes {
					if len(note.OriginParts) == 0 {
						continue
					}
					addDefinition(note.Expression, note.Meaning, note.PartOfSpeech, note.Memo, note.Examples, note.Sources, notebook.FamilyDefinitions, nil, note.OriginParts, nbID, sessionTitle, note.ID)
				}
			}
		}
	}

	// Load book-scoped semantic concepts and relations directly from YAML
	// (the same source ingestion uses). Concepts with the same concept_key
	// across sessions merge into one entry, with members unioned. Relations
	// reference concept keys; the response carries them as keys so the
	// frontend doesn't need to map IDs.
	concepts, conceptKeysByOrigin, err := h.loadEtymologyConcepts(ctx, reader, notebookID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load semantic concepts: %w", err))
	}

	// Build proto origins with per-sense word counts
	originSources := reader.SourceResolver(notebookID, notebook.FamilyEtymology)
	var protoOrigins []*apiv1.EtymologyOriginPart
	for _, o := range origins {
		var forms []*apiv1.EtymologyOriginForm
		for _, f := range o.Forms {
			forms = append(forms, &apiv1.EtymologyOriginForm{
				Form: f.Form,
				Role: f.Role,
				Note: f.Note,
			})
		}
		// Concept membership for this origin sense — empty when the origin
		// participates in no concept on this notebook.
		var conceptKeys []string
		if keys, ok := conceptKeysByOrigin[originKey(o.Origin, o.SessionTitle)]; ok {
			conceptKeys = keys
		}
		protoOrigins = append(protoOrigins, &apiv1.EtymologyOriginPart{
			Origin:       o.Origin,
			Type:         o.Type,
			Language:     o.Language,
			Meaning:      o.Meaning,
			WordCount:    int32(originWordCounts[originKey(o.Origin, o.SessionTitle)]),
			Forms:        forms,
			ConceptKeys:  conceptKeys,
			SessionTitle: o.SessionTitle,
			FieldSources: fieldSourcesToProto(originSources, o.Sources),
		})
	}

	// Group origins by meaning for the "By Meaning" tab
	meaningMap := make(map[string][]*apiv1.EtymologyOriginPart)
	var meaningOrder []string
	for _, o := range protoOrigins {
		meaning := o.Meaning
		if _, exists := meaningMap[meaning]; !exists {
			meaningOrder = append(meaningOrder, meaning)
		}
		meaningMap[meaning] = append(meaningMap[meaning], o)
	}

	var meaningGroups []*apiv1.EtymologyMeaningGroup
	for _, meaning := range meaningOrder {
		meaningGroups = append(meaningGroups, &apiv1.EtymologyMeaningGroup{
			Meaning: meaning,
			Origins: meaningMap[meaning],
		})
	}

	license := reader.NotebookLicense(notebookID, notebook.FamilyEtymology)
	return connect.NewResponse(&apiv1.GetEtymologyNotebookResponse{
		Origins:         protoOrigins,
		Definitions:     definitions,
		MeaningGroups:   meaningGroups,
		OriginCount:     int32(len(origins)),
		DefinitionCount: int32(len(definitions)),
		Concepts:        concepts,
		License:         license.License,
		LicenseUrl:      license.LicenseURL,
		Sources:         notebookSourcesToProto(license.Sources),
	}), nil
}

// loadEtymologyConcepts merges per-session concept declarations into one
// proto entry per (notebook_id, concept_key) and attaches each concept's
// outgoing relations. Returns the proto list plus a map keyed by the same
// (origin, sessionTitle) tuple GetEtymologyNotebook uses for word counts,
// containing the concept keys whose membership includes that origin sense.
//
// Members are still session-scoped at the YAML layer (per the schema), but
// across sessions of the same book they fold into one concept whose
// members[] is the union. session_title on each member preserves
// provenance for the frontend to bucket "this session vs other" rendering.
func (h *NotebookHandler) loadEtymologyConcepts(
	ctx context.Context,
	reader *notebook.Reader,
	notebookID string,
) ([]*apiv1.SemanticConcept, map[string][]string, error) {
	conceptSrc := notebook.NewYAMLSemanticConceptSource(reader)
	conceptRows, err := conceptSrc.FindAll(ctx)
	if err != nil {
		return nil, nil, err
	}
	relSrc := notebook.NewYAMLConceptRelationSource(reader)
	relRows, err := relSrc.FindAll(ctx)
	if err != nil {
		return nil, nil, err
	}

	type conceptAcc struct {
		proto   *apiv1.SemanticConcept
		members map[string]bool // (origin, language, sessionTitle) dedupe key
	}
	concepts := make(map[string]*conceptAcc)
	var order []string
	originKey := func(origin, sessionTitle string) string {
		return strings.ToLower(strings.TrimSpace(origin)) + "\x00" + sessionTitle
	}
	conceptKeysByOrigin := make(map[string][]string)
	seenOriginConcept := make(map[string]bool) // (originKey, conceptKey) -> already tagged

	for _, row := range conceptRows {
		if row.NotebookID != notebookID {
			continue
		}
		acc, ok := concepts[row.Key]
		if !ok {
			acc = &conceptAcc{
				proto: &apiv1.SemanticConcept{
					NotebookId: row.NotebookID,
					ConceptKey: row.Key,
					Meaning:    row.Meaning,
					Note:       row.Note,
				},
				members: make(map[string]bool),
			}
			concepts[row.Key] = acc
			order = append(order, row.Key)
		}
		for _, m := range row.Members {
			dedup := strings.ToLower(strings.TrimSpace(m.Origin)) + "|" + m.Language + "|" + row.SessionTitle
			if acc.members[dedup] {
				continue
			}
			acc.members[dedup] = true
			acc.proto.Members = append(acc.proto.Members, &apiv1.SemanticConceptMember{
				Origin: &apiv1.EtymologyOriginPart{
					Origin:   m.Origin,
					Language: m.Language,
				},
				SessionTitle: row.SessionTitle,
			})
			// Tag this origin sense with the concept key so the per-
			// origin response can render its concept memberships.
			tagKey := originKey(m.Origin, row.SessionTitle) + "\x01" + row.Key
			if !seenOriginConcept[tagKey] {
				seenOriginConcept[tagKey] = true
				ok := originKey(m.Origin, row.SessionTitle)
				conceptKeysByOrigin[ok] = append(conceptKeysByOrigin[ok], row.Key)
			}
		}
	}

	for _, rel := range relRows {
		if rel.NotebookID != notebookID {
			continue
		}
		acc, ok := concepts[rel.FromKey]
		if !ok {
			// Endpoint not declared in this book — skip rather than emit
			// a half-built concept; the validator already warned.
			continue
		}
		acc.proto.OutgoingRelations = append(acc.proto.OutgoingRelations, &apiv1.ConceptRelation{
			Type:           rel.Type,
			IsDirected:     rel.IsDirected,
			FromConceptKey: rel.FromKey,
			ToConceptKey:   rel.ToKey,
		})
		// Materialise the reverse direction for symmetric relations so
		// either endpoint's outgoing_relations carries the edge — frontend
		// then doesn't need to scan every concept to find inbound links.
		if !rel.IsDirected {
			revAcc, ok := concepts[rel.ToKey]
			if ok {
				revAcc.proto.OutgoingRelations = append(revAcc.proto.OutgoingRelations, &apiv1.ConceptRelation{
					Type:           rel.Type,
					IsDirected:     false,
					FromConceptKey: rel.ToKey,
					ToConceptKey:   rel.FromKey,
				})
			}
		}
	}

	out := make([]*apiv1.SemanticConcept, 0, len(order))
	for _, k := range order {
		out = append(out, concepts[k].proto)
	}
	return out, conceptKeysByOrigin, nil
}

// overlayUserDefinitions merges the requesting user's PRIVATE registrations
// (user_notebook_definitions) onto already-read story notebooks, additively, so
// registered words surface as highlights/cards for THAT user only. No-op when
// the per-user store isn't configured (YAML-only / no-DB dev) or the user isn't
// signed in. This is the reader side of the notes→content bridge (the quiz side
// lives in quiz.Service).
func (h *NotebookHandler) overlayUserDefinitions(ctx context.Context, userID int64, notebookID string, notebooks []notebook.StoryNotebook, notebookPaths []string) []notebook.StoryNotebook {
	if h.userDefsRepo == nil || userID <= 0 {
		return notebooks
	}
	rows, err := h.userDefsRepo.ListForUser(ctx, userID, notebookID)
	if err != nil {
		slog.Warn("load user definitions overlay failed", "notebook", notebookID, "error", err)
		return notebooks
	}
	return notebook.ApplyUserDefinitionsOverlay(notebookID, notebooks, notebookPaths, rows)
}

// RegisterDefinition saves the caller's PRIVATE highlight registration. In DB
// mode it ensures the global notes identity row (find-or-create by
// sense/expression — a stable WORD identity so per-user learning_logs bind) and
// upserts the caller's OWN row in user_notebook_definitions (their authoritative
// meaning/pos/examples + where in the book); another user's copy is untouched.
// In YAML-only / no-DB dev it falls back to the YAML note repository.
func (h *NotebookHandler) RegisterDefinition(
	ctx context.Context,
	req *connect.Request[apiv1.RegisterDefinitionRequest],
) (*connect.Response[apiv1.RegisterDefinitionResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	notebookIDRaw := req.Msg.GetNotebookId()
	if err := h.ensureNotebookVisible(ctx, userID, notebookIDRaw); err != nil {
		return nil, err
	}
	defsDir := "notebooks/definitions"
	if len(h.notebooksConfig.DefinitionsDirectories) > 0 && h.notebooksConfig.DefinitionsDirectories[0] != "" {
		defsDir = h.notebooksConfig.DefinitionsDirectories[0]
	}
	checkPath := filepath.Join(defsDir, filepath.FromSlash(notebookIDRaw)+".yml")
	rel, err := filepath.Rel(defsDir, checkPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid notebook_id"))
	}
	expression := req.Msg.GetExpression()
	meaning := req.Msg.GetMeaning()
	sceneIndex := int(req.Msg.GetSceneIndex())

	// The learning-history reconstruction keys a note's scene by its
	// notebook_notes Group (the event TITLE) and Subgroup (the scene TITLE), and
	// the quiz binds a card's logs via GetLogs(event, scene.Title, …). So the
	// link MUST carry the resolved event+scene titles, not the raw request field
	// — otherwise a registered word's card is reconstructed under scene "" and
	// GetLogs never matches, leaving the card permanently "unstudied" (its SRS
	// state never persists). We resolve the titles from the served content, which
	// also makes the per-user overlay key (event) agree with the history key. In
	// YAML-only / no-DB dev we keep the original behavior (Group = notebook_file).
	group := req.Msg.GetNotebookFile()
	subgroup := ""
	if h.userDefsRepo != nil {
		group, subgroup = h.resolveSceneLocation(notebookIDRaw, req.Msg.GetNotebookFile(), sceneIndex)
	}

	note := &notebook.NoteRecord{
		Usage: expression, Entry: expression, Meaning: meaning,
		DefinitionsDir: defsDir, NotebookFile: req.Msg.GetNotebookFile(),
		SceneIndex:   sceneIndex,
		PartOfSpeech: req.Msg.GetPartOfSpeech(), Examples: req.Msg.GetExamples(),
		NotebookNotes: []notebook.NotebookNote{{NotebookType: "book", NotebookID: notebookIDRaw, Group: group, Subgroup: subgroup}},
	}
	// Always ensure the global notes identity row (also the YAML-mode write path).
	if err := h.noteRepository.Create(ctx, note); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create note: %w", err))
	}
	// DB mode: the registration is PRIVATE — store the caller's own copy keyed by
	// note identity, meaning the shared notes row is only a word-identity anchor.
	// The overlay row's `event` is the resolved event title so the reader/quiz
	// overlay lands on the same scene the history binds to.
	if h.userDefsRepo != nil {
		if err := h.userDefsRepo.Upsert(ctx, userID, notebookIDRaw, note.ID,
			group, sceneIndex,
			meaning, req.Msg.GetPartOfSpeech(), req.Msg.GetExamples()); err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("save user definition: %w", err))
		}
	}
	return connect.NewResponse(&apiv1.RegisterDefinitionResponse{}), nil
}

// resolveSceneLocation reads the served content for notebookID and returns the
// event TITLE and scene TITLE for the scene identified by notebookFile (matched
// by file path first, then by event title) and sceneIndex. These are the exact
// keys the learning-history reconstruction (notebook_notes Group/Subgroup) and
// the quiz's GetLogs bind on, so a registered word's card retains its SRS state.
// Best-effort: on any resolution miss it falls back to (notebookFile, "") so a
// registration still succeeds (it just won't bind history until re-resolved).
func (h *NotebookHandler) resolveSceneLocation(notebookID, notebookFile string, sceneIndex int) (eventTitle, sceneTitle string) {
	eventTitle, sceneTitle = notebookFile, ""
	reader, err := h.newReader()
	if err != nil {
		return
	}
	notebooks, paths, err := reader.ReadStoryNotebooksWithPaths(notebookID)
	if err != nil {
		return
	}
	for i, nb := range notebooks {
		path := ""
		if i < len(paths) {
			path = paths[i]
		}
		if notebookFile == path || notebookFile == nb.Event {
			eventTitle = nb.Event
			if sceneIndex >= 0 && sceneIndex < len(nb.Scenes) {
				sceneTitle = nb.Scenes[sceneIndex].Title
			}
			return
		}
	}
	return
}

// DeleteDefinition removes ONLY the caller's own registration (scoped by
// user_id) in DB mode; in YAML-only / no-DB dev it falls back to the YAML note
// repository. The shared global notes row and other users' copies are untouched.
func (h *NotebookHandler) DeleteDefinition(
	ctx context.Context,
	req *connect.Request[apiv1.DeleteDefinitionRequest],
) (*connect.Response[apiv1.DeleteDefinitionResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	if err := h.ensureNotebookVisible(ctx, userID, req.Msg.GetNotebookId()); err != nil {
		return nil, err
	}
	if h.userDefsRepo != nil {
		if err := h.userDefsRepo.DeleteForUserByExpression(ctx, userID, req.Msg.GetNotebookId(), req.Msg.GetExpression()); err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("delete user definition: %w", err))
		}
		return connect.NewResponse(&apiv1.DeleteDefinitionResponse{}), nil
	}
	if err := h.noteRepository.Delete(ctx, req.Msg.GetNotebookId(), req.Msg.GetExpression()); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("delete note: %w", err))
	}
	return connect.NewResponse(&apiv1.DeleteDefinitionResponse{}), nil
}
