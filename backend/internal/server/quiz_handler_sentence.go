package server

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// What the learner sees for a failed Word → Sentence start or submit, before
// the error code.
const (
	msgSentenceStartFailed = "Couldn't load the words for Word → Sentence."
	msgSentencesNotChecked = "Couldn't check your sentences."
)

// sentenceSessionIDBase starts the ids of the Word → Sentence cards that have
// no database note (legacy id-less words). It is above the Word → Meaning and
// Meaning → Word session ids (which start at sessionIDBase), so an Exclude on a
// sentence card can't resolve to a card of another part of the same session.
const sentenceSessionIDBase = sessionIDBase + 1<<30

// StartSentenceQuiz loads the words due in Word → Sentence for the picked
// notebooks (and sections). Each card carries its database note id, so any
// server instance can grade its answer; a card without one is kept in this
// instance's sentenceStore.
func (h *QuizHandler) StartSentenceQuiz(ctx context.Context, req *connect.Request[apiv1.StartSentenceQuizRequest]) (*connect.Response[apiv1.StartSentenceQuizResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	notebookIDs, sectionTitles, err := resolveNotebookSections(req.Msg.GetNotebookIds(), req.Msg.GetNotebookSections())
	if err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	cards, err := h.svc.LoadSentenceCards(userID, notebookIDs, req.Msg.GetIncludeUnstudied(), sectionTitles,
		req.Msg.GetExcludeStandardDue(), req.Msg.GetExcludeReverseDue())
	if err != nil {
		var notFound *quiz.NotFoundError
		if errors.As(err, &notFound) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New(failureMessage(ctx, msgSentenceStartFailed, apperr.SentenceNotebookNotFound, err, "notebooks", notebookIDs)))
		}
		return nil, connect.NewError(connect.CodeInternal, errors.New(failureMessage(ctx, msgSentenceStartFailed, apperr.SentenceLoadFailed, err, "notebooks", notebookIDs)))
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
			slog.Warn("sentence quiz: sense-id→note-id map failed; using session ids", "error", merr)
		} else {
			realIDs = m
		}
	}
	localStore := make(map[int64]quiz.Card)
	nextID := int64(sentenceSessionIDBase + 1)
	protoCards := make([]*apiv1.SentenceCard, 0, len(cards))
	for _, card := range cards {
		noteID, ok := realIDs[card.ID]
		if !ok || noteID <= 0 {
			noteID = nextID
			nextID++
			localStore[noteID] = card
		}
		protoCards = append(protoCards, &apiv1.SentenceCard{
			NoteId: noteID, Entry: card.Entry, OriginalEntry: card.OriginalEntry, Meaning: card.Meaning,
			Examples: examplesToProto(card.Examples), NotebookName: card.NotebookName,
			ConceptHead: card.ConceptHead, ConceptMembers: card.ConceptMembers,
		})
	}
	h.mu.Lock()
	h.sentenceStore = localStore
	h.mu.Unlock()
	return connect.NewResponse(&apiv1.StartSentenceQuizResponse{Cards: protoCards}), nil
}

// BatchSubmitSentenceAnswers grades a batch of Word → Sentence answers with ONE
// model request (falling back to one request per answer only when the batched
// response can't be read) and saves each under its word's sentence series. A
// "Don't know" (is_skipped) is saved as a normal miss without grading. An answer
// whose card can't be found is neither graded nor saved, and one whose save
// fails is not saved; their responses carry the coded reason (SAV-2xx /
// SNT-106). A grading failure fails the whole batch with an SNT code, before
// anything is saved.
func (h *QuizHandler) BatchSubmitSentenceAnswers(ctx context.Context, req *connect.Request[apiv1.BatchSubmitSentenceAnswersRequest]) (*connect.Response[apiv1.BatchSubmitSentenceAnswersResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	answers := req.Msg.GetAnswers()
	userID, _ := auth.UserIDFromContext(ctx)

	noteIDs, origins := batchNoteRefs(answers)
	var loaded map[string][]notebook.LearningHistory
	cards, resolveErrs := resolveBatch(ctx, h, h.sentenceStore, noteIDs, origins,
		func(notes []*notebook.NoteRecord, origins []string) ([]quiz.Card, []error) {
			cards, errs, histories := h.svc.ResolveSentenceCardsForBatch(userID, notes, origins)
			loaded = histories
			return cards, errs
		})

	grades, err := gradeBatch(ctx, answers,
		func(i int) bool { return answers[i].GetIsSkipped() || resolveErrs[i] != nil },
		func(ctx context.Context, idx []int) ([]quiz.GradeResult, error) {
			subCards := make([]quiz.Card, len(idx))
			subSentences := make([]string, len(idx))
			subRT := make([]int64, len(idx))
			for k, i := range idx {
				subCards[k] = cards[i]
				subSentences[k] = answers[i].GetSentence()
				subRT[k] = answers[i].GetResponseTimeMs()
			}
			return h.svc.GradeSentenceAnswerBatch(ctx, userID, subCards, subSentences, subRT)
		},
		func(i int) (quiz.GradeResult, error) {
			return h.svc.GradeSentenceAnswer(ctx, userID, cards[i], answers[i].GetSentence(), answers[i].GetResponseTimeMs())
		},
	)
	if err != nil {
		return nil, sentenceGradeError(ctx, err, "note_ids", noteIDs)
	}

	nbNames := make([]string, len(cards))
	for i := range cards {
		nbNames[i] = cards[i].NotebookName
	}
	ctx = h.preloadHistories(ctx, nbNames, loaded)

	responses := make([]*apiv1.SubmitSentenceAnswerResponse, len(answers))
	for i := range answers {
		if resolveErrs[i] != nil {
			responses[i] = &apiv1.SubmitSentenceAnswerResponse{Error: failureMessage(ctx, msgAnswerNotSaved, apperr.Unknown, resolveErrs[i],
				"note_id", noteIDs[i], "notebook", origins[i], "quiz_type", notebook.QuizTypeSentence)}
			continue
		}
		saved, err := h.svc.SaveSentenceResultInfo(ctx, userID, cards[i], grades[i], answers[i].GetResponseTimeMs())
		if err != nil {
			// Reported on this answer, like an unresolvable one, so the answers
			// already saved in this batch are not submitted (and saved) again.
			responses[i] = &apiv1.SubmitSentenceAnswerResponse{Error: failureMessage(ctx, msgAnswerNotSaved, apperr.SentenceSaveFailed, err,
				"note_id", noteIDs[i], "notebook", cards[i].NotebookName, "quiz_type", notebook.QuizTypeSentence)}
			continue
		}
		responses[i] = &apiv1.SubmitSentenceAnswerResponse{
			Correct:           grades[i].Correct,
			Entry:             cards[i].Entry,
			Meaning:           cards[i].Meaning,
			Reason:            grades[i].Reason,
			CorrectedSentence: grades[i].CorrectedSentence,
			GrammarNote:       grades[i].GrammarNote,
			Examples:          examplesToProto(cards[i].Examples),
			WordDetail:        toProtoWordDetail(cards[i].WordDetail),
			NextReviewDate:    saved.NextReviewDate,
			LearnedAt:         saved.LearnedAt,
			SenseId:           cards[i].ID,
			AttemptId:         saved.ID,
		}
	}
	return connect.NewResponse(&apiv1.BatchSubmitSentenceAnswersResponse{Responses: responses}), nil
}

// examplesToProto converts card examples with their attribution. Only use it
// for a card that shows the word itself: a card that asks for the word must not
// carry the attribution, whose ref or link often is the word.
func examplesToProto(examples []quiz.Example) []*apiv1.Example {
	out := make([]*apiv1.Example, 0, len(examples))
	for _, ex := range examples {
		out = append(out, &apiv1.Example{Text: ex.Text, Speaker: ex.Speaker, Highlight: ex.Highlight, Source: attributionToProto(ex.Source)})
	}
	return out
}

// sentenceGradeErrorCode is the SNT code of a failure to grade sentences: no
// key, a key without credits, a rejected key, or any other grading failure.
func sentenceGradeErrorCode(err error) apperr.Code {
	if errors.Is(err, inference.ErrNoCredential) {
		return apperr.SentenceNoKey
	}
	var pe *inference.ProviderError
	if errors.As(err, &pe) {
		if pe.IsQuota() {
			return apperr.SentenceKeyNoCredits
		}
		if pe.IsInvalidKey() {
			return apperr.SentenceKeyInvalid
		}
	}
	return apperr.SentenceGradeFailed
}

// sentenceGradeError is the RPC error for sentences that couldn't be graded:
// the learner's message with its SNT code (see failureMessage), under the same
// Connect status mapGradeError gives that cause.
func sentenceGradeError(ctx context.Context, err error, attrs ...any) *connect.Error {
	code := sentenceGradeErrorCode(err)
	status := connect.CodeInternal
	switch code {
	case apperr.SentenceNoKey:
		status = connect.CodeFailedPrecondition
	case apperr.SentenceKeyNoCredits:
		status = connect.CodeResourceExhausted
	case apperr.SentenceKeyInvalid:
		status = connect.CodeUnauthenticated
	}
	return connect.NewError(status, errors.New(failureMessage(ctx, msgSentencesNotChecked, code, err, attrs...)))
}

// relearnGradeError maps a Relearn grading failure: a Word → Sentence card's
// failure carries its SNT code (gradeRelearn) and is shown with it; every
// other card keeps mapGradeError.
func relearnGradeError(ctx context.Context, err error, attrs ...any) *connect.Error {
	if apperr.CodeOf(err) == apperr.Unknown {
		return mapGradeError(err)
	}
	return sentenceGradeError(ctx, err, attrs...)
}

func sentenceReviewCountsToProto(c quiz.SentenceReviewCounts) *apiv1.SentenceReviewCounts {
	return &apiv1.SentenceReviewCounts{
		Due:             int32(c.Due),
		WithoutStandard: int32(c.WithoutStandard),
		WithoutReverse:  int32(c.WithoutReverse),
		WithoutBoth:     int32(c.WithoutBoth),
	}
}
