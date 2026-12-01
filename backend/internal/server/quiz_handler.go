// Package server provides Connect RPC handlers for the quiz service.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/gen-protos/api/v1/apiv1connect"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// QuizHandler implements the QuizServiceHandler interface.
type QuizHandler struct {
	apiv1connect.UnimplementedQuizServiceHandler

	svc            *quiz.Service
	noteRepository notebook.NoteRepository
	mu             sync.Mutex
	noteStore      map[int64]quiz.Card
	reverseStore   map[int64]quiz.ReverseCard
	freeformCards  []quiz.FreeformCard
	freeformStore  map[int64]quiz.FreeformCard
	relearnStore   map[int64]quiz.RelearnCard
	// grammarStore holds the in-flight grammar blanks for the current session,
	// keyed by the ephemeral note_id (same id scheme as noteStore) so Submit,
	// Override, and Skip all resolve a blank the same way vocab cards do.
	grammarStore map[int64]grammarBlankCtx
	nextID       int64
}

// sessionIDBase offsets every ephemeral per-session card id (the noteStore /
// reverseStore / freeformStore / grammarStore keys) into a high range that
// cannot collide with DATABASE note ids. The Learn page and etymology browse
// pass a real DB note_id to SkipWord/ResumeWord/Override, and resolveCardInfo
// consults the ephemeral session stores BEFORE the DB; without this offset a
// small DB note_id could match a stale session card left by an earlier quiz
// (e.g. a grammar blank whose id happened to equal that note's primary key),
// resolving the deliberate action to the wrong card. Session ids start well
// above any realistic DB primary key so the two id spaces stay disjoint.
const sessionIDBase int64 = 1 << 32

// NewQuizHandler creates a new QuizHandler.
func NewQuizHandler(svc *quiz.Service) *QuizHandler {
	return &QuizHandler{
		svc:           svc,
		noteStore:     make(map[int64]quiz.Card),
		reverseStore:  make(map[int64]quiz.ReverseCard),
		freeformStore: make(map[int64]quiz.FreeformCard),
		relearnStore:  make(map[int64]quiz.RelearnCard),
		grammarStore:  make(map[int64]grammarBlankCtx),
		nextID:        sessionIDBase + 1,
	}
}

func (h *QuizHandler) SetNoteRepository(repo notebook.NoteRepository) {
	h.noteRepository = repo
}

func (h *QuizHandler) GetQuizOptions(ctx context.Context, req *connect.Request[apiv1.GetQuizOptionsRequest]) (*connect.Response[apiv1.GetQuizOptionsResponse], error) {
	userID, _ := auth.UserIDFromContext(ctx)
	summaries, err := h.svc.LoadNotebookSummaries(userID, req.Msg.GetIncludeUnstudied())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load notebook summaries: %w", err))
	}
	sort.Slice(summaries, func(i, j int) bool {
		di, dj := summaries[i].LatestDate, summaries[j].LatestDate
		if !di.Equal(dj) {
			return di.After(dj)
		}
		return summaries[i].NotebookID < summaries[j].NotebookID
	})
	protoSummaries := make([]*apiv1.NotebookSummary, 0, len(summaries))
	for _, s := range summaries {
		var sections []*apiv1.NotebookSectionSummary
		for _, sec := range s.Sections {
			sections = append(sections, &apiv1.NotebookSectionSummary{
				Title:                       sec.Title,
				ReviewCount:                 int32(sec.ReviewCount),
				ReverseReviewCount:          int32(sec.ReverseReviewCount),
				EtymologyReviewCount:        int32(sec.EtymologyReviewCount),
				EtymologyReverseReviewCount: int32(sec.EtymologyReverseReviewCount),
				GrammarReviewCount:          int32(sec.GrammarReviewCount),
			})
		}
		protoSummaries = append(protoSummaries, &apiv1.NotebookSummary{
			NotebookId: s.NotebookID, Name: s.Name, ReviewCount: int32(s.ReviewCount),
			Kind: s.Kind, ReverseReviewCount: int32(s.ReverseReviewCount),
			EtymologyReviewCount:        int32(s.EtymologyReviewCount),
			EtymologyReverseReviewCount: int32(s.EtymologyReverseReviewCount),
			GrammarReviewCount:          int32(s.GrammarReviewCount),
			VocabularyCount:             int32(s.VocabularyCount),
			HasContent:                  s.HasContent,
			Sections:                    sections,
		})
	}
	return connect.NewResponse(&apiv1.GetQuizOptionsResponse{Notebooks: protoSummaries}), nil
}

func (h *QuizHandler) StartQuiz(ctx context.Context, req *connect.Request[apiv1.StartQuizRequest]) (*connect.Response[apiv1.StartQuizResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	notebookIDs, sectionTitles, err := resolveNotebookSections(req.Msg.GetNotebookIds(), req.Msg.GetNotebookSections())
	if err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	cards, err := h.svc.LoadCards(userID, notebookIDs, req.Msg.GetIncludeUnstudied(), sectionTitles)
	if err != nil {
		var notFoundErr *quiz.NotFoundError
		if errors.As(err, &notFoundErr) {
			return nil, connect.NewError(connect.CodeNotFound, err)
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load cards: %w", err))
	}
	realIDs := map[string]int64{}
	if h.noteRepository != nil {
		senseIDs := make([]string, 0, len(cards))
		for _, c := range cards {
			if c.ID != "" {
				senseIDs = append(senseIDs, c.ID)
			}
		}
		if m, merr := h.noteRepository.FindIDsBySenseIDs(ctx, senseIDs); merr != nil {
			slog.Warn("quiz: sense-id→note-id map failed; using session ids", "error", merr)
		} else {
			realIDs = m
		}
	}
	localStore := make(map[int64]quiz.Card)
	nextID := sessionIDBase + 1
	var flashcards []*apiv1.Flashcard
	for _, card := range cards {
		noteID, ok := realIDs[card.ID]
		if !ok || noteID <= 0 {
			noteID = nextID
			nextID++
			localStore[noteID] = card
		}
		var examples []*apiv1.Example
		for _, ex := range card.Examples {
			examples = append(examples, &apiv1.Example{Text: ex.Text, Speaker: ex.Speaker, Highlight: ex.Highlight})
		}
		flashcards = append(flashcards, &apiv1.Flashcard{
			NoteId: noteID, Entry: card.Entry, Examples: examples, OriginalEntry: card.OriginalEntry,
			ConceptHead: card.ConceptHead, ConceptMembers: card.ConceptMembers, ConceptMeaning: card.ConceptMeaning,
			NotebookName: card.NotebookName,
		})
	}
	h.mu.Lock()
	h.noteStore = localStore
	h.nextID = nextID
	h.mu.Unlock()
	return connect.NewResponse(&apiv1.StartQuizResponse{Flashcards: flashcards}), nil
}

func (h *QuizHandler) SubmitAnswer(ctx context.Context, req *connect.Request[apiv1.SubmitAnswerRequest]) (*connect.Response[apiv1.SubmitAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	noteID := req.Msg.GetNoteId()
	card, ok := h.resolveCard(ctx, userID, noteID, req.Msg.GetNotebookName())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("note %d not found", noteID))
	}
	var grade quiz.GradeResult
	var err error
	if req.Msg.GetIsSkipped() {
		grade = skippedGradeResult()
	} else {
		grade, err = h.svc.GradeNotebookAnswer(ctx, userID, card, req.Msg.GetAnswer(), req.Msg.GetResponseTimeMs())
		if err != nil {
			return nil, mapGradeError(err)
		}
	}
	learnedAt, nextReviewDate, err := h.svc.SaveResultInfo(ctx, userID, card, grade, req.Msg.GetResponseTimeMs())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("update learning history: %w", err))
	}
	return connect.NewResponse(&apiv1.SubmitAnswerResponse{
		Correct: grade.Correct, Meaning: card.Meaning, Reason: grade.Reason,
		WordDetail: toProtoWordDetail(card.WordDetail), NextReviewDate: nextReviewDate,
		LearnedAt: learnedAt, Images: card.Images, SenseId: card.ID,
	}), nil
}

func toProtoWordDetail(wd quiz.WordDetail) *apiv1.WordDetail {
	if wd.Origin == "" && wd.Pronunciation == "" && wd.PartOfSpeech == "" && len(wd.Synonyms) == 0 && len(wd.Antonyms) == 0 && wd.Memo == "" && len(wd.OriginParts) == 0 {
		return nil
	}
	var parts []*apiv1.WordOriginPart
	for _, p := range wd.OriginParts {
		parts = append(parts, &apiv1.WordOriginPart{Origin: p.Origin, Type: p.Type, Language: p.Language, Meaning: p.Meaning})
	}
	return &apiv1.WordDetail{Origin: wd.Origin, Pronunciation: wd.Pronunciation, PartOfSpeech: wd.PartOfSpeech, Synonyms: wd.Synonyms, Antonyms: wd.Antonyms, Memo: wd.Memo, OriginParts: parts}
}

// resolveNotebookSections normalises a quiz request's notebook selection.
// When notebookSections is non-empty it takes precedence and produces both
// the flat list of notebook IDs and a per-notebook section filter map.
// Otherwise it falls back to the legacy notebookIDs list with no section
// filtering (an empty filter means "all sections").
//
// Empty results return an InvalidArgument error so callers can surface a
// consistent "select at least one notebook" message regardless of which
// field the client populated.
func resolveNotebookSections(notebookIDs []string, notebookSections []*apiv1.NotebookSection) ([]string, map[string][]string, error) {
	if len(notebookSections) > 0 {
		ids := make([]string, 0, len(notebookSections))
		filter := make(map[string][]string, len(notebookSections))
		for _, sec := range notebookSections {
			id := sec.GetNotebookId()
			if id == "" {
				continue
			}
			ids = append(ids, id)
			if titles := sec.GetSectionTitles(); len(titles) > 0 {
				filter[id] = titles
			}
		}
		if len(ids) == 0 {
			return nil, nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("notebook_sections must include at least one notebook_id"))
		}
		return ids, filter, nil
	}
	if len(notebookIDs) == 0 {
		return nil, nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("notebook_ids must include at least one item"))
	}
	return notebookIDs, nil, nil
}

func validateRequest(msg proto.Message) *connect.Error {
	if err := protovalidate.Validate(msg); err != nil {
		connectErr := connect.NewError(connect.CodeInvalidArgument, err)
		var valErr *protovalidate.ValidationError
		if errors.As(err, &valErr) {
			var fieldViolations []*errdetails.BadRequest_FieldViolation
			for _, v := range valErr.Violations {
				fieldViolations = append(fieldViolations, &errdetails.BadRequest_FieldViolation{Field: protovalidate.FieldPathString(v.Proto.GetField()), Description: v.Proto.GetMessage()})
			}
			if detail, detailErr := connect.NewErrorDetail(&errdetails.BadRequest{FieldViolations: fieldViolations}); detailErr == nil {
				connectErr.AddDetail(detail)
			}
		}
		return connectErr
	}
	return nil
}

func (h *QuizHandler) StartReverseQuiz(ctx context.Context, req *connect.Request[apiv1.StartReverseQuizRequest]) (*connect.Response[apiv1.StartReverseQuizResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	notebookIDs, sectionTitles, err := resolveNotebookSections(req.Msg.GetNotebookIds(), req.Msg.GetNotebookSections())
	if err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	cards, err := h.svc.LoadReverseCards(userID, notebookIDs, req.Msg.GetListMissingContext(), req.Msg.GetIncludeUnstudied(), sectionTitles)
	if err != nil {
		var notFoundErr *quiz.NotFoundError
		if errors.As(err, &notFoundErr) {
			return nil, connect.NewError(connect.CodeNotFound, err)
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load reverse cards: %w", err))
	}
	// Stamp each card with its REAL DB note id so the submit path can
	// re-resolve it statelessly (serverless-safe: start and submit can hit
	// different instances, so an in-memory session store is unreliable). Cards
	// without a real id (legacy id-less entries) fall back to an ephemeral
	// session id held in the in-memory store, as before.
	realIDs := map[string]int64{}
	if h.noteRepository != nil {
		senseIDs := make([]string, 0, len(cards))
		for _, c := range cards {
			if c.ID != "" {
				senseIDs = append(senseIDs, c.ID)
			}
		}
		if m, merr := h.noteRepository.FindIDsBySenseIDs(ctx, senseIDs); merr != nil {
			slog.Warn("reverse quiz: sense-id→note-id map failed; using session ids", "error", merr)
		} else {
			realIDs = m
		}
	}
	localStore := make(map[int64]quiz.ReverseCard)
	nextID := sessionIDBase + 1
	var flashcards []*apiv1.ReverseFlashcard
	for _, card := range cards {
		noteID, ok := realIDs[card.ID]
		if !ok || noteID <= 0 {
			noteID = nextID
			nextID++
			localStore[noteID] = card
		}
		var contexts []*apiv1.ContextSentence
		for _, c := range card.Contexts {
			contexts = append(contexts, &apiv1.ContextSentence{Context: c.Context, MaskedContext: c.MaskedContext})
		}
		flashcards = append(flashcards, &apiv1.ReverseFlashcard{
			NoteId: noteID, Meaning: card.Meaning, Contexts: contexts,
			NotebookName: card.NotebookName, StoryTitle: card.StoryTitle, SceneTitle: card.SceneTitle,
			ConceptHead: card.ConceptHead, ConceptMembers: card.ConceptMembers, ConceptMeaning: card.ConceptMeaning,
		})
	}
	h.mu.Lock()
	h.reverseStore = localStore
	h.nextID = nextID
	h.mu.Unlock()
	return connect.NewResponse(&apiv1.StartReverseQuizResponse{Flashcards: flashcards}), nil
}

// resolveReverseCard returns the ReverseCard a submit answer refers to. A real
// DB note id (< sessionIDBase) is re-resolved STATELESSLY via the loader, so the
// submit works even on a different/cold serverless instance than the one that
// started the quiz. A legacy ephemeral session id (>= sessionIDBase) is read
// from the in-memory store (same-instance only, as before).
func (h *QuizHandler) resolveReverseCard(ctx context.Context, userID, noteID int64, originNotebookID string) (quiz.ReverseCard, bool) {
	// Fast path: the card is still in this instance's store (warm instance, or a
	// legacy ephemeral session id). Checked first so same-instance submits and
	// tests that inject the store keep working.
	h.mu.Lock()
	card, ok := h.reverseStore[noteID]
	h.mu.Unlock()
	if ok {
		return card, true
	}
	// Stateless path: a real DB note id (< sessionIDBase) re-resolves via the
	// loader, so the submit works on a different/cold instance. A session id
	// (>= sessionIDBase) only ever lives in the store — a miss is a miss.
	if noteID <= 0 || noteID >= sessionIDBase || h.noteRepository == nil {
		return quiz.ReverseCard{}, false
	}
	note, err := h.noteRepository.FindByID(ctx, noteID)
	if err != nil || note == nil {
		return quiz.ReverseCard{}, false
	}
	// originNotebookID disambiguates a word shared across notebooks under one
	// sense_id, so the feedback card is the notebook the learner was quizzed
	// from (not whichever card the loader emits first).
	resolved, found, err := h.svc.ResolveReverseCardByNote(userID, note, originNotebookID)
	if err != nil || !found {
		return quiz.ReverseCard{}, false
	}
	return resolved, true
}

// resolveCard is the standard-quiz analogue of resolveReverseCard: store-first
// (warm instance / legacy session id), else a real DB note id re-resolves via
// the loader so the submit works on a cold/different serverless instance.
func (h *QuizHandler) resolveCard(ctx context.Context, userID, noteID int64, originNotebookID string) (quiz.Card, bool) {
	h.mu.Lock()
	card, ok := h.noteStore[noteID]
	h.mu.Unlock()
	if ok {
		return card, true
	}
	if noteID <= 0 || noteID >= sessionIDBase || h.noteRepository == nil {
		return quiz.Card{}, false
	}
	note, err := h.noteRepository.FindByID(ctx, noteID)
	if err != nil || note == nil {
		return quiz.Card{}, false
	}
	// originNotebookID disambiguates a word shared across notebooks under one
	// sense_id, so feedback shows the notebook the learner was quizzed from.
	resolved, found, err := h.svc.ResolveCardByNote(userID, note, originNotebookID)
	if err != nil || !found {
		return quiz.Card{}, false
	}
	return resolved, true
}

// resolveBatch is resolveCard / resolveReverseCard for a whole batch: store
// hits as before, and every other answer's note resolved through resolveNotes
// in one call, so a batch loads each notebook once instead of once per answer.
func resolveBatch[C any](ctx context.Context, h *QuizHandler, store map[int64]C, noteIDs []int64, originNotebookIDs []string,
	resolveNotes func(notes []*notebook.NoteRecord, originNotebookIDs []string) ([]C, []bool)) ([]C, []bool) {
	cards := make([]C, len(noteIDs))
	resolved := make([]bool, len(noteIDs))
	var pending []int
	var notes []*notebook.NoteRecord
	var origins []string
	for i, noteID := range noteIDs {
		h.mu.Lock()
		card, ok := store[noteID]
		h.mu.Unlock()
		if ok {
			cards[i], resolved[i] = card, true
			continue
		}
		if noteID <= 0 || noteID >= sessionIDBase || h.noteRepository == nil {
			continue
		}
		note, err := h.noteRepository.FindByID(ctx, noteID)
		if err != nil || note == nil {
			continue
		}
		pending = append(pending, i)
		notes = append(notes, note)
		origins = append(origins, originNotebookIDs[i])
	}
	if len(pending) == 0 {
		return cards, resolved
	}
	found, ok := resolveNotes(notes, origins)
	for k, i := range pending {
		cards[i], resolved[i] = found[k], ok[k]
	}
	return cards, resolved
}

func (h *QuizHandler) SubmitReverseAnswer(ctx context.Context, req *connect.Request[apiv1.SubmitReverseAnswerRequest]) (*connect.Response[apiv1.SubmitReverseAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	noteID := req.Msg.GetNoteId()
	card, ok := h.resolveReverseCard(ctx, userID, noteID, req.Msg.GetNotebookName())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("note %d not found", noteID))
	}
	var grade quiz.GradeResult
	var err error
	if req.Msg.GetIsSkipped() {
		grade = skippedGradeResult()
	} else {
		grade, err = h.svc.GradeReverseAnswer(ctx, userID, card, req.Msg.GetAnswer(), req.Msg.GetResponseTimeMs())
		if err != nil {
			return nil, mapGradeError(err)
		}
	}
	var learnedAt, nextReviewDate string
	if grade.Classification != string(inference.ClassificationSynonym) {
		var err error
		if learnedAt, nextReviewDate, err = h.svc.SaveReverseResultInfo(ctx, userID, card, grade, req.Msg.GetResponseTimeMs()); err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("update learning history: %w", err))
		}
	} else {
		learnedAt, nextReviewDate = h.svc.GetLatestLearnedInfo(userID, card.NotebookName, card.ID, card.Expression, notebook.QuizTypeReverse)
	}
	var contexts []string
	for _, c := range card.Contexts {
		contexts = append(contexts, c.Context)
	}
	return connect.NewResponse(&apiv1.SubmitReverseAnswerResponse{
		Correct: grade.Correct, Expression: card.Expression, Meaning: card.Meaning, Reason: grade.Reason,
		Contexts: contexts, WordDetail: toProtoWordDetail(card.WordDetail), Classification: grade.Classification,
		NextReviewDate: nextReviewDate, LearnedAt: learnedAt, Images: card.Images, SenseId: card.ID,
	}), nil
}

func (h *QuizHandler) StartFreeformQuiz(ctx context.Context, req *connect.Request[apiv1.StartFreeformQuizRequest]) (*connect.Response[apiv1.StartFreeformQuizResponse], error) {
	userID, _ := auth.UserIDFromContext(ctx)
	cards, err := h.svc.LoadAllWords(userID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load all words: %w", err))
	}
	nextReviewDates, err := h.svc.GetFreeformNextReviewDates(userID, cards)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("get next review dates: %w", err))
	}
	h.mu.Lock()
	h.freeformCards = cards
	h.mu.Unlock()
	seen := make(map[string]struct{}, len(cards)*2)
	expressions := make([]string, 0, len(cards))
	addExpr := func(expr string) {
		lower := strings.ToLower(expr)
		if expr != "" {
			if _, ok := seen[lower]; !ok {
				seen[lower] = struct{}{}
				expressions = append(expressions, expr)
			}
		}
	}
	for _, card := range cards {
		addExpr(card.Expression)
		addExpr(card.OriginalExpression)
	}
	return connect.NewResponse(&apiv1.StartFreeformQuizResponse{WordCount: int32(len(cards)), Expressions: expressions, ExpressionNextReviewDate: nextReviewDates}), nil
}

func (h *QuizHandler) SubmitFreeformAnswer(ctx context.Context, req *connect.Request[apiv1.SubmitFreeformAnswerRequest]) (*connect.Response[apiv1.SubmitFreeformAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	h.mu.Lock()
	cards := h.freeformCards
	h.mu.Unlock()
	if len(cards) == 0 {
		// Serverless-safe: the deck isn't in this instance's memory (a cold or
		// different instance than StartFreeformQuiz). Re-load it statelessly so
		// the typed word can still be graded against the user's words.
		reloaded, lerr := h.svc.LoadAllWords(userID)
		if lerr != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load words: %w", lerr))
		}
		cards = reloaded
	}
	grade, err := h.svc.GradeFreeformAnswer(ctx, userID, req.Msg.GetWord(), req.Msg.GetMeaning(), req.Msg.GetResponseTimeMs(), cards)
	if err != nil {
		return nil, mapGradeError(err)
	}
	var learnedAt, nextReviewDate, senseID string
	var noteID int64
	if grade.MatchedCard != nil {
		var err error
		if learnedAt, nextReviewDate, err = h.svc.SaveFreeformResultInfo(ctx, userID, *grade.MatchedCard, grade, req.Msg.GetResponseTimeMs()); err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("update learning history: %w", err))
		}
		senseID = grade.MatchedCard.ID
		h.mu.Lock()
		noteID = h.nextID
		h.nextID++
		h.freeformStore[noteID] = *grade.MatchedCard
		h.mu.Unlock()
	}
	return connect.NewResponse(&apiv1.SubmitFreeformAnswerResponse{
		Correct: grade.Correct, Word: grade.Word, Meaning: grade.Meaning, Reason: grade.Reason,
		Context: grade.Context, NotebookName: grade.NotebookName,
		WordDetail: func() *apiv1.WordDetail {
			if grade.MatchedCard != nil {
				return toProtoWordDetail(grade.MatchedCard.WordDetail)
			}
			return nil
		}(),
		NextReviewDate: nextReviewDate, LearnedAt: learnedAt, NoteId: noteID, SenseId: senseID,
		Images: func() []string {
			if grade.MatchedCard != nil {
				return grade.MatchedCard.Images
			}
			return nil
		}(),
	}), nil
}

func (h *QuizHandler) resolveCardInfo(ctx context.Context, noteID int64) (*quiz.CardInfo, error) {
	h.mu.Lock()
	if card, ok := h.noteStore[noteID]; ok {
		h.mu.Unlock()
		info := quiz.CardInfoFromCard(card)
		return &info, nil
	}
	if card, ok := h.reverseStore[noteID]; ok {
		h.mu.Unlock()
		info := quiz.CardInfoFromReverseCard(card)
		return &info, nil
	}
	if fcard, ok := h.freeformStore[noteID]; ok {
		h.mu.Unlock()
		info := quiz.CardInfoFromFreeformCard(fcard)
		return &info, nil
	}
	if bc, ok := h.grammarStore[noteID]; ok {
		h.mu.Unlock()
		// Grammar history is a flat "journal"-titled bucket keyed by the
		// correction id, so Override/Skip target it the same way.
		info := quiz.CardInfo{
			NotebookName: bc.notebookID,
			StoryTitle:   notebook.JournalStoryTitle,
			Expression:   bc.blank.SenseID,
			ID:           bc.blank.SenseID,
		}
		return &info, nil
	}
	if rc, ok := h.relearnStore[noteID]; ok {
		h.mu.Unlock()
		// A grammar blank drilled in Relearn can be deliberately Excluded via
		// the same SkipWord RPC as everywhere else. The relearn store is keyed
		// by the stable relearnCardID hash, so resolve it here to the same
		// flat "journal" bucket keyed by the correction id the live grammar
		// quiz uses — the skip lands on the identical (notebook, senseID)
		// learning-history slot.
		if rc.IsGrammar() {
			info := quiz.CardInfo{
				NotebookName: rc.NotebookName,
				StoryTitle:   notebook.JournalStoryTitle,
				Expression:   rc.GrammarCard().SenseID,
				ID:           rc.GrammarCard().SenseID,
			}
			return &info, nil
		}
		info := quiz.CardInfo{NotebookName: rc.NotebookName, Expression: rc.Entry}
		return &info, nil
	}
	h.mu.Unlock()

	// A real (small, stable) DB note id resolves directly — a vocabulary word
	// Excluded/Overridden from the Learn page or a cold instance. Carry the DB
	// note id so the deliberate Exclude (SkipWord/ResumeWord) can target this
	// exact note in DB mode — homograph-safe — without re-resolving by expression.
	if h.noteRepository != nil {
		if noteRecord, err := h.noteRepository.FindByID(ctx, noteID); err == nil {
			var notebookName, group, subgroup string
			if len(noteRecord.NotebookNotes) > 0 {
				nn := noteRecord.NotebookNotes[0]
				notebookName = nn.NotebookID
				group = nn.Group
				subgroup = nn.Subgroup
			}
			if notebookName == "" {
				return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("note %d has no linked notebook", noteID))
			}
			expression := noteRecord.Entry
			if expression == "" {
				expression = noteRecord.Usage
			}
			info := quiz.CardInfo{NotebookName: notebookName, StoryTitle: group, SceneTitle: subgroup, Expression: expression, NoteID: noteRecord.ID}
			return &info, nil
		}
	}

	// Store miss on a grammar/relearn id. The grammar/relearn stores are
	// per-instance, so on a cold/different serverless instance Override / Skip /
	// Resume must re-resolve the id the SAME stateless way the submit paths do
	// (resolveGrammarBlank / resolveRelearnCard: rebuild the posts/pool, re-hash
	// by the stable content hash, match) instead of 404ing — otherwise a "Mark as
	// Correct" / Exclude lands on a note_id that FindByID can't map (the id is a
	// grammarBlankID/relearnCardID hash, not a notes row) and the RPC 404s only
	// when the override happens to hit a different instance than the quiz did.
	if h.svc != nil {
		userID, _ := auth.UserIDFromContext(ctx)
		// Grammar: match the stable grammarBlankID hash against EVERY correction
		// (due or not) — the override fires AFTER the answer saved, so the blank
		// is no longer due and resolveGrammarBlank's due-only re-materialization
		// would miss it.
		if refs, err := h.svc.AllGrammarMistakeRefs(userID); err == nil {
			for _, r := range refs {
				if grammarBlankID(r.NotebookID, r.EntryID, quiz.GrammarBlank{SenseID: r.SenseID, Incorrect: r.Incorrect}) == noteID {
					return &quiz.CardInfo{
						NotebookName: r.NotebookID,
						StoryTitle:   notebook.JournalStoryTitle,
						Expression:   r.SenseID,
						ID:           r.SenseID,
					}, nil
				}
			}
		}
		if rc, ok := h.resolveRelearnCard(ctx, userID, noteID); ok {
			if rc.IsGrammar() {
				return &quiz.CardInfo{
					NotebookName: rc.NotebookName,
					StoryTitle:   notebook.JournalStoryTitle,
					Expression:   rc.GrammarCard().SenseID,
					ID:           rc.GrammarCard().SenseID,
				}, nil
			}
			return &quiz.CardInfo{NotebookName: rc.NotebookName, Expression: rc.Entry}, nil
		}
	}

	if h.noteRepository == nil {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("note %d not found: no active quiz session and no database configured", noteID))
	}
	return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("note %d not found in database", noteID))
}

func protoQuizTypeToNotebook(qt apiv1.QuizType) notebook.QuizType {
	switch qt {
	case apiv1.QuizType_QUIZ_TYPE_REVERSE:
		return notebook.QuizTypeReverse
	case apiv1.QuizType_QUIZ_TYPE_FREEFORM:
		return notebook.QuizTypeFreeform
	case apiv1.QuizType_QUIZ_TYPE_ETYMOLOGY_ORIGIN:
		return notebook.QuizTypeEtymologyOrigin
	case apiv1.QuizType_QUIZ_TYPE_GRAMMAR:
		return notebook.QuizTypeGrammar
	default:
		return notebook.QuizTypeNotebook
	}
}

func (h *QuizHandler) SkipWord(ctx context.Context, req *connect.Request[apiv1.SkipWordRequest]) (*connect.Response[apiv1.SkipWordResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	info, err := h.resolveCardInfo(ctx, req.Msg.GetNoteId())
	if err != nil {
		return nil, wordNotFoundError(err, "excluded")
	}
	quizTypes := protoQuizTypesToNotebook(req.Msg.GetQuizTypes())
	userID, _ := auth.UserIDFromContext(ctx)
	if err := h.svc.SkipWord(userID, *info, req.Msg.GetSkipUntil(), quizTypes); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("skip word: %w", err))
	}
	return connect.NewResponse(&apiv1.SkipWordResponse{}), nil
}

func (h *QuizHandler) ResumeWord(ctx context.Context, req *connect.Request[apiv1.ResumeWordRequest]) (*connect.Response[apiv1.ResumeWordResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	info, err := h.resolveCardInfo(ctx, req.Msg.GetNoteId())
	if err != nil {
		return nil, wordNotFoundError(err, "resumed")
	}
	quizTypes := protoQuizTypesToNotebook(req.Msg.GetQuizTypes())
	userID, _ := auth.UserIDFromContext(ctx)
	if err := h.svc.ResumeWord(userID, *info, quizTypes); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("resume word: %w", err))
	}
	return connect.NewResponse(&apiv1.ResumeWordResponse{}), nil
}

// protoQuizTypesToNotebook converts a repeated proto QuizType list to the
// internal notebook.QuizType slice. Used by SkipWord/ResumeWord which
// accept multiple types per request.
func protoQuizTypesToNotebook(qts []apiv1.QuizType) []notebook.QuizType {
	out := make([]notebook.QuizType, 0, len(qts))
	for _, qt := range qts {
		out = append(out, protoQuizTypeToNotebook(qt))
	}
	return out
}

// etymologyWordCardInfo builds the CardInfo that addresses one derived word's
// learning-history slot by its (notebook_id, expression). notebookID is the
// definitions-book id that owns the word — the SAME id the origin-family builder
// reads exclusion under (learning-history L2) — so excluding here drops the word
// from its origin family in the Relearn quiz. This mirrors
// grammarMistakeCardInfo: keyed by a stable string identity, no DB note_id.
func etymologyWordCardInfo(notebookID, expression string) quiz.CardInfo {
	return quiz.CardInfo{
		NotebookName: notebookID,
		Expression:   expression,
	}
}

// ExcludeEtymologyWord sets the etymology-origin skipped_at marker for one
// derived family word, addressed by its stable (notebook_id, expression). It
// reuses the same SkipWord / SetSkippedAt path (and EnsureExpressionStubForSkip
// when the word has no log yet) every other card's Exclude uses — no DB note_id
// required, so it works for YAML-only notebooks.
func (h *QuizHandler) ExcludeEtymologyWord(
	ctx context.Context,
	req *connect.Request[apiv1.ExcludeEtymologyWordRequest],
) (*connect.Response[apiv1.ExcludeEtymologyWordResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	info := etymologyWordCardInfo(req.Msg.GetNotebookId(), req.Msg.GetExpression())
	if err := h.svc.SkipWord(userID, info, "", []notebook.QuizType{notebook.QuizTypeEtymologyOrigin}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("exclude etymology word: %w", err))
	}
	return connect.NewResponse(&apiv1.ExcludeEtymologyWordResponse{}), nil
}

// ResumeEtymologyWord clears the etymology-origin skipped_at marker for one
// derived family word, making it due again in its origin family.
func (h *QuizHandler) ResumeEtymologyWord(
	ctx context.Context,
	req *connect.Request[apiv1.ResumeEtymologyWordRequest],
) (*connect.Response[apiv1.ResumeEtymologyWordResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	info := etymologyWordCardInfo(req.Msg.GetNotebookId(), req.Msg.GetExpression())
	if err := h.svc.ResumeWord(userID, info, []notebook.QuizType{notebook.QuizTypeEtymologyOrigin}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("resume etymology word: %w", err))
	}
	return connect.NewResponse(&apiv1.ResumeEtymologyWordResponse{}), nil
}

// wordNotFoundError turns resolveCardInfo's not-found (an id the server can no
// longer map to a word, e.g. a session card id on a different instance than
// the quiz ran on) into a plain message the learner sees on the card, naming
// what didn't happen. Other errors pass through.
func wordNotFoundError(err error, action string) error {
	if connect.CodeOf(err) != connect.CodeNotFound {
		return err
	}
	return connect.NewError(connect.CodeNotFound,
		fmt.Errorf("couldn't find this word on the server (its quiz session may have ended), so it wasn't %s — start the quiz again to retry", action))
}

// overrideError maps an OverrideAnswer / UndoOverrideAnswer failure to the
// code and message the learner sees on the card. A missing attempt is
// CodeNotFound — never a success with an empty result.
func overrideError(err error, action string) *connect.Error {
	switch {
	case errors.Is(err, quiz.ErrOverrideNotLatest):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, learning.ErrLogNotFound):
		return connect.NewError(connect.CodeNotFound,
			fmt.Errorf("couldn't find this answer in your history, so it wasn't %s", action))
	}
	return connect.NewError(connect.CodeInternal, fmt.Errorf("%s: %w", action, err))
}

func (h *QuizHandler) OverrideAnswer(ctx context.Context, req *connect.Request[apiv1.OverrideAnswerRequest]) (*connect.Response[apiv1.OverrideAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	if req.Msg.MarkCorrect == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("mark_correct is required"))
	}
	action := "marked incorrect"
	if req.Msg.GetMarkCorrect() {
		action = "marked correct"
	}
	info, err := h.resolveCardInfo(ctx, req.Msg.GetNoteId())
	if err != nil {
		return nil, wordNotFoundError(err, action)
	}
	info.NoteID = req.Msg.GetNoteId()
	info.ID = req.Msg.GetSenseId()
	info.LearnedAt = req.Msg.GetLearnedAt()
	mc := req.Msg.GetMarkCorrect()
	info.MarkCorrect = &mc
	quizType := protoQuizTypeToNotebook(req.Msg.GetQuizType())
	userID, _ := auth.UserIDFromContext(ctx)

	res, err := h.svc.OverrideAnswer(userID, *info, quizType)
	if err != nil {
		return nil, overrideError(err, action)
	}
	return connect.NewResponse(&apiv1.OverrideAnswerResponse{
		NextReviewDate:       res.NextReviewDate,
		OriginalQuality:      int32(res.OriginalQuality),
		OriginalStatus:       res.OriginalStatus,
		OriginalIntervalDays: int32(res.OriginalIntervalDays),
	}), nil
}

func (h *QuizHandler) UndoOverrideAnswer(ctx context.Context, req *connect.Request[apiv1.UndoOverrideAnswerRequest]) (*connect.Response[apiv1.UndoOverrideAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	const action = "undone"
	info, err := h.resolveCardInfo(ctx, req.Msg.GetNoteId())
	if err != nil {
		return nil, wordNotFoundError(err, action)
	}
	info.NoteID = req.Msg.GetNoteId()
	info.ID = req.Msg.GetSenseId()
	info.LearnedAt = req.Msg.GetLearnedAt()
	info.OriginalQuality = int(req.Msg.GetOriginalQuality())
	info.OriginalStatus = req.Msg.GetOriginalStatus()
	info.OriginalIntervalDays = int(req.Msg.GetOriginalIntervalDays())
	quizType := protoQuizTypeToNotebook(req.Msg.GetQuizType())
	userID, _ := auth.UserIDFromContext(ctx)
	correct, nextReviewDate, err := h.svc.UndoOverrideAnswer(userID, *info, quizType)
	if err != nil {
		return nil, overrideError(err, action)
	}
	return connect.NewResponse(&apiv1.UndoOverrideAnswerResponse{
		Correct:        correct,
		NextReviewDate: nextReviewDate,
	}), nil
}
