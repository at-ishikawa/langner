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
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/pronunciation"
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
	// sentenceStore holds the Word → Sentence cards without a database note
	// id, keyed by ids from sentenceSessionIDBase (see StartSentenceQuiz).
	sentenceStore map[int64]quiz.Card
	freeformCards []quiz.FreeformCard
	freeformStore map[int64]quiz.FreeformCard
	relearnStore  map[int64]quiz.RelearnCard
	// grammarStore holds the in-flight grammar blanks for the current session,
	// keyed by the ephemeral note_id (same id scheme as noteStore) so Submit,
	// Override, and Skip all resolve a blank the same way vocab cards do.
	grammarStore map[int64]grammarBlankCtx
	nextID       int64
	// pronunciation serves root pronunciations (GetPronunciation).
	pronunciation *pronunciation.Service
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
		sentenceStore: make(map[int64]quiz.Card),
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
				CombinedReviewCount:         int32(sec.CombinedReviewCount),
				SentenceReviewCounts:        sentenceReviewCountsToProto(sec.SentenceReviewCounts),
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
			CombinedReviewCount:         int32(s.CombinedReviewCount),
			SentenceReviewCounts:        sentenceReviewCountsToProto(s.SentenceReviewCounts),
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
		flashcards = append(flashcards, &apiv1.Flashcard{
			NoteId: noteID, Entry: card.Entry, Examples: examplesToProto(card.Examples), OriginalEntry: card.OriginalEntry,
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
	card, err := h.resolveCard(ctx, userID, req.Msg.GetNoteId(), req.Msg.GetNotebookName())
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New(failureMessage(ctx, msgAnswerNotSaved, apperr.Unknown, err,
			"note_id", req.Msg.GetNoteId(), "notebook", req.Msg.GetNotebookName(), "quiz_type", notebook.QuizTypeNotebook)))
	}
	var grade quiz.GradeResult
	if req.Msg.GetIsSkipped() {
		grade = skippedGradeResult()
	} else {
		grade, err = h.svc.GradeNotebookAnswer(ctx, userID, card, req.Msg.GetAnswer(), req.Msg.GetResponseTimeMs())
		if err != nil {
			return nil, mapGradeError(err)
		}
	}
	saved, err := h.svc.SaveResultInfo(ctx, userID, card, grade, req.Msg.GetResponseTimeMs())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("update learning history: %w", err))
	}
	return connect.NewResponse(&apiv1.SubmitAnswerResponse{
		Correct: grade.Correct, Meaning: card.Meaning, Reason: grade.Reason,
		WordDetail: toProtoWordDetail(card.WordDetail), NextReviewDate: saved.NextReviewDate,
		LearnedAt: saved.LearnedAt, Images: card.Images, SenseId: card.ID, AttemptId: saved.ID,
	}), nil
}

func toProtoWordDetail(wd quiz.WordDetail) *apiv1.WordDetail {
	if wd.Origin == "" && wd.Pronunciation == "" && wd.PartOfSpeech == "" && len(wd.Synonyms) == 0 && len(wd.Antonyms) == 0 && wd.Memo == "" && wd.Note == "" && len(wd.OriginParts) == 0 && len(wd.FieldSources) == 0 {
		return nil
	}
	return &apiv1.WordDetail{Origin: wd.Origin, Pronunciation: wd.Pronunciation, PartOfSpeech: wd.PartOfSpeech, Synonyms: wd.Synonyms, Antonyms: wd.Antonyms, Memo: wd.Memo, Note: wd.Note, OriginParts: wordOriginPartsToProto(wd.OriginParts), FieldSources: resolvedFieldSourcesToProto(wd.FieldSources)}
}

func wordOriginPartsToProto(parts []quiz.WordOriginPart) []*apiv1.WordOriginPart {
	var out []*apiv1.WordOriginPart
	for _, p := range parts {
		out = append(out, &apiv1.WordOriginPart{Origin: p.Origin, Type: p.Type, Language: p.Language, Meaning: p.Meaning, FieldSources: resolvedFieldSourcesToProto(p.FieldSources)})
	}
	return out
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
	var cards []quiz.ReverseCard
	if req.Msg.GetExcludeStandardDue() {
		// A combined Standard + Reverse session asks for review state; the
		// missing-context listing is a different selection, so refuse the mix
		// instead of silently ignoring one of the two flags.
		if req.Msg.GetListMissingContext() {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("exclude_standard_due cannot be combined with list_missing_context"))
		}
		cards, err = h.svc.LoadReverseCardsExcludingStandard(userID, notebookIDs, req.Msg.GetIncludeUnstudied(), sectionTitles)
	} else {
		cards, err = h.svc.LoadReverseCards(userID, notebookIDs, req.Msg.GetListMissingContext(), req.Msg.GetIncludeUnstudied(), sectionTitles)
	}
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

// resolveReverseCard returns the ReverseCard a submit answer refers to, or an
// error saying why it has none (see resolveBatch).
func (h *QuizHandler) resolveReverseCard(ctx context.Context, userID, noteID int64, originNotebookID string) (quiz.ReverseCard, error) {
	cards, errs := resolveBatch(ctx, h, h.reverseStore, []int64{noteID}, []string{originNotebookID},
		func(notes []*notebook.NoteRecord, origins []string) ([]quiz.ReverseCard, []error) {
			cards, errs, _ := h.svc.ResolveReverseCardsForBatch(userID, notes, origins)
			return cards, errs
		})
	return cards[0], errs[0]
}

// resolveCard is the standard-quiz analogue of resolveReverseCard.
func (h *QuizHandler) resolveCard(ctx context.Context, userID, noteID int64, originNotebookID string) (quiz.Card, error) {
	cards, errs := resolveBatch(ctx, h, h.noteStore, []int64{noteID}, []string{originNotebookID},
		func(notes []*notebook.NoteRecord, origins []string) ([]quiz.Card, []error) {
			cards, errs, _ := h.svc.ResolveCardsForBatch(userID, notes, origins)
			return cards, errs
		})
	return cards[0], errs[0]
}

// resolveBatch returns the card each submitted answer refers to. The card is
// read from this instance's store first (warm instance, or a legacy ephemeral
// session id >= sessionIDBase, which only ever lives there). Otherwise a real
// DB note id is re-resolved STATELESSLY through resolveNotes, so the submit
// works on a different/cold serverless instance than the one that started the
// quiz; all those notes are resolved in one call, so a batch loads each
// notebook once instead of once per answer. originNotebookIDs disambiguate a
// word shared across notebooks under one sense_id.
//
// errs[i] is nil when cards[i] was found; otherwise it is a coded error
// (apperr.Save*) whose detail says why answer i has no card — the caller must
// report it on that answer instead of saving anything for it.
func resolveBatch[C any](ctx context.Context, h *QuizHandler, store map[int64]C, noteIDs []int64, originNotebookIDs []string,
	resolveNotes func(notes []*notebook.NoteRecord, originNotebookIDs []string) ([]C, []error)) ([]C, []error) {
	cards := make([]C, len(noteIDs))
	errs := make([]error, len(noteIDs))
	var pending []int
	var notes []*notebook.NoteRecord
	var origins []string
	// The answers' notes are fetched in one round of queries, not one per
	// answer; a note missing from the result is reported per answer below.
	byID, lookupErr := lookupNotes(ctx, h, store, noteIDs)
	for i, noteID := range noteIDs {
		h.mu.Lock()
		card, ok := store[noteID]
		h.mu.Unlock()
		if ok {
			cards[i] = card
			continue
		}
		if noteID <= 0 || noteID >= sessionIDBase {
			errs[i] = apperr.Errorf(apperr.SaveSessionGone, "session card id %d is not in this server instance's quiz session store", noteID)
			continue
		}
		if h.noteRepository == nil {
			errs[i] = apperr.Errorf(apperr.SaveNoDatabase, "the server has no note database to look up note %d", noteID)
			continue
		}
		if lookupErr != nil {
			errs[i] = apperr.Errorf(apperr.SaveNoteLookupFailed, "could not look up note %d: %w", noteID, lookupErr)
			continue
		}
		note := byID[noteID]
		if note == nil {
			errs[i] = apperr.Errorf(apperr.SaveNoteMissing, "note %d does not exist", noteID)
			continue
		}
		pending = append(pending, i)
		notes = append(notes, note)
		origins = append(origins, originNotebookIDs[i])
	}
	if len(pending) == 0 {
		return cards, errs
	}
	found, foundErrs := resolveNotes(notes, origins)
	for k, i := range pending {
		cards[i], errs[i] = found[k], foundErrs[k]
	}
	return cards, errs
}

// lookupNotes fetches, in one call, the DB notes of the answers that are not
// in this instance's store and carry a real note id, keyed by id. It returns
// nil (and no error) when there is nothing to look up or no note database.
func lookupNotes[C any](ctx context.Context, h *QuizHandler, store map[int64]C, noteIDs []int64) (map[int64]*notebook.NoteRecord, error) {
	if h.noteRepository == nil {
		return nil, nil
	}
	var ids []int64
	h.mu.Lock()
	for _, id := range noteIDs {
		if _, ok := store[id]; ok || id <= 0 || id >= sessionIDBase {
			continue
		}
		ids = append(ids, id)
	}
	h.mu.Unlock()
	if len(ids) == 0 {
		return nil, nil
	}
	found, err := h.noteRepository.FindByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*notebook.NoteRecord, len(found))
	for i := range found {
		byID[found[i].ID] = &found[i]
	}
	return byID, nil
}

func (h *QuizHandler) SubmitReverseAnswer(ctx context.Context, req *connect.Request[apiv1.SubmitReverseAnswerRequest]) (*connect.Response[apiv1.SubmitReverseAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	card, err := h.resolveReverseCard(ctx, userID, req.Msg.GetNoteId(), req.Msg.GetNotebookName())
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New(failureMessage(ctx, msgAnswerNotSaved, apperr.Unknown, err,
			"note_id", req.Msg.GetNoteId(), "notebook", req.Msg.GetNotebookName(), "quiz_type", notebook.QuizTypeReverse)))
	}
	var grade quiz.GradeResult
	if req.Msg.GetIsSkipped() {
		grade = skippedGradeResult()
	} else {
		grade, err = h.svc.GradeReverseAnswer(ctx, userID, card, req.Msg.GetAnswer(), req.Msg.GetResponseTimeMs())
		if err != nil {
			return nil, mapGradeError(err)
		}
	}
	var saved quiz.SavedAttempt
	if grade.Classification != string(inference.ClassificationSynonym) {
		var err error
		if saved, err = h.svc.SaveReverseResultInfo(ctx, userID, card, grade, req.Msg.GetResponseTimeMs()); err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("update learning history: %w", err))
		}
	} else {
		saved.LearnedAt, saved.NextReviewDate = h.svc.GetLatestLearnedInfo(userID, card.NotebookName, card.ID, card.Expression, notebook.QuizTypeReverse)
	}
	var contexts []string
	for _, c := range card.Contexts {
		contexts = append(contexts, c.Context)
	}
	return connect.NewResponse(&apiv1.SubmitReverseAnswerResponse{
		Correct: grade.Correct, Expression: card.Expression, Meaning: card.Meaning, Reason: grade.Reason,
		Contexts: contexts, WordDetail: toProtoWordDetail(card.WordDetail), Classification: grade.Classification,
		NextReviewDate: saved.NextReviewDate, LearnedAt: saved.LearnedAt, Images: card.Images, SenseId: card.ID,
		AttemptId: saved.ID,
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
	var saved quiz.SavedAttempt
	var senseID string
	var noteID int64
	if grade.MatchedCard != nil {
		var err error
		if saved, err = h.svc.SaveFreeformResultInfo(ctx, userID, *grade.MatchedCard, grade, req.Msg.GetResponseTimeMs()); err != nil {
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
		NextReviewDate: saved.NextReviewDate, LearnedAt: saved.LearnedAt, NoteId: noteID, SenseId: senseID,
		AttemptId: saved.ID,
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
	if card, ok := h.sentenceStore[noteID]; ok {
		h.mu.Unlock()
		info := quiz.CardInfoFromCard(card)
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
				return nil, connect.NewError(connect.CodeNotFound, apperr.Errorf(apperr.ActionNoteWithoutNotebook, "note %d has no linked notebook", noteID))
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
		if rc, err := h.resolveRelearnCard(ctx, userID, noteID); err == nil {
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
		return nil, connect.NewError(connect.CodeNotFound, apperr.Errorf(apperr.ActionNoDatabase, "note %d not found: no active quiz session and no database configured", noteID))
	}
	return nil, connect.NewError(connect.CodeNotFound, apperr.Errorf(apperr.ActionUnknownID, "note %d is in no quiz session store, not in the database, and no grammar mistake or relearn card", noteID))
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
	case apiv1.QuizType_QUIZ_TYPE_SENTENCE:
		return notebook.QuizTypeSentence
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
		return nil, actionError(ctx, msgExcludeFailed, err, "note_id", req.Msg.GetNoteId())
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
		return nil, actionError(ctx, msgResumeFailed, err, "note_id", req.Msg.GetNoteId())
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

// overrideCardInfo returns the CardInfo of the attempt Mark as correct /
// incorrect or Undo rewrites. With an attempt id the attempt is identified by
// it alone — the service finds the user's row by id — so the word isn't
// looked up. Without one (a server keeping learning history in YAML, which
// has no row ids) the word is resolved from noteID and the service finds the
// attempt by word and date.
func (h *QuizHandler) overrideCardInfo(ctx context.Context, attemptID, noteID int64) (*quiz.CardInfo, error) {
	if attemptID > 0 {
		return &quiz.CardInfo{AttemptID: attemptID}, nil
	}
	return h.resolveCardInfo(ctx, noteID)
}

func (h *QuizHandler) OverrideAnswer(ctx context.Context, req *connect.Request[apiv1.OverrideAnswerRequest]) (*connect.Response[apiv1.OverrideAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	if req.Msg.MarkCorrect == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("mark_correct is required"))
	}
	summary := msgMarkIncorrectFailed
	if req.Msg.GetMarkCorrect() {
		summary = msgMarkCorrectFailed
	}
	quizType := protoQuizTypeToNotebook(req.Msg.GetQuizType())
	attrs := []any{"attempt_id", req.Msg.GetAttemptId(), "note_id", req.Msg.GetNoteId(), "sense_id", req.Msg.GetSenseId(), "learned_at", req.Msg.GetLearnedAt(), "quiz_type", quizType}
	info, err := h.overrideCardInfo(ctx, req.Msg.GetAttemptId(), req.Msg.GetNoteId())
	if err != nil {
		return nil, actionError(ctx, summary, err, attrs...)
	}
	info.NoteID = req.Msg.GetNoteId()
	info.ID = req.Msg.GetSenseId()
	info.LearnedAt = req.Msg.GetLearnedAt()
	mc := req.Msg.GetMarkCorrect()
	info.MarkCorrect = &mc
	userID, _ := auth.UserIDFromContext(ctx)

	res, err := h.svc.OverrideAnswer(userID, *info, quizType)
	if err != nil {
		return nil, actionError(ctx, summary, err, append(attrs, "notebook", info.NotebookName, "expression", info.Expression)...)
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
	quizType := protoQuizTypeToNotebook(req.Msg.GetQuizType())
	attrs := []any{"attempt_id", req.Msg.GetAttemptId(), "note_id", req.Msg.GetNoteId(), "sense_id", req.Msg.GetSenseId(), "learned_at", req.Msg.GetLearnedAt(), "quiz_type", quizType}
	info, err := h.overrideCardInfo(ctx, req.Msg.GetAttemptId(), req.Msg.GetNoteId())
	if err != nil {
		return nil, actionError(ctx, msgUndoFailed, err, attrs...)
	}
	info.NoteID = req.Msg.GetNoteId()
	info.ID = req.Msg.GetSenseId()
	info.LearnedAt = req.Msg.GetLearnedAt()
	info.OriginalQuality = int(req.Msg.GetOriginalQuality())
	info.OriginalStatus = req.Msg.GetOriginalStatus()
	info.OriginalIntervalDays = int(req.Msg.GetOriginalIntervalDays())
	userID, _ := auth.UserIDFromContext(ctx)
	correct, nextReviewDate, err := h.svc.UndoOverrideAnswer(userID, *info, quizType)
	if err != nil {
		return nil, actionError(ctx, msgUndoFailed, err, append(attrs, "notebook", info.NotebookName, "expression", info.Expression)...)
	}
	return connect.NewResponse(&apiv1.UndoOverrideAnswerResponse{
		Correct:        correct,
		NextReviewDate: nextReviewDate,
	}), nil
}
