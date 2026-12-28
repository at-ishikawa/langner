package server

import (
	"context"
	"errors"
	"math/rand"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// What the learner sees for a failed Root Family quiz action, before the
// error code.
const (
	msgRootFamilyOptionsFailed  = "Couldn't load the root families."
	msgRootFamilyStartFailed    = "Couldn't start the root family quiz."
	msgRootFamilyRoundFailed    = "Couldn't save this round."
	msgRootFamilyExcludeFailed  = "Couldn't exclude this root family."
	msgRootFamilyResumeFailed   = "Couldn't resume this root family."
	msgRootFamilyExcludedFailed = "Couldn't load the excluded root families."
	msgRootFamilyMarkFailed     = "Couldn't change this answer."
	msgRootFamilyUndoFailed     = "Couldn't undo this change."
)

// rootFamilyError is the RPC error for a failed Root Family quiz call: the
// learner's message with the error code, the detail logged once (see
// failureMessage). A grader credential problem keeps the actionable message
// every quiz shows for it (mapGradeError).
func rootFamilyError(ctx context.Context, summary string, err error, attrs ...any) *connect.Error {
	var pe *inference.ProviderError
	if errors.Is(err, inference.ErrNoCredential) || (errors.As(err, &pe) && (pe.IsQuota() || pe.IsInvalidKey())) {
		failureMessage(ctx, summary, apperr.RootFamilyGradeFailed, err, attrs...)
		return mapGradeError(err)
	}
	status := connect.CodeInternal
	switch apperr.CodeOf(err) {
	case apperr.RootFamilyNotFound, apperr.RootFamilyNotebookNotFound, apperr.RootFamilyNotExcluded, apperr.RelearnRootFamilyGone,
		apperr.RootFamilyAttemptNotFound:
		status = connect.CodeNotFound
	case apperr.RootFamilyWordNotInRound, apperr.RootFamilyInvalidSubmission, apperr.RootFamilyUndoInvalid,
		apperr.RootFamilyTargetMismatch, apperr.RootFamilyInvalidPage:
		status = connect.CodeInvalidArgument
	case apperr.RootFamilyAttemptNotLatest, apperr.RelearnRootFamilyUndrillable:
		status = connect.CodeFailedPrecondition
	}
	return connect.NewError(status, errors.New(failureMessage(ctx, summary, apperr.RootFamilyFailed, err, attrs...)))
}

func rootFamilyKeyFromProto(k *apiv1.RootFamilyKey) learning.RootFamilyKey {
	return learning.RootFamilyKey{NotebookID: k.GetNotebookId(), Origin: k.GetOrigin(), Language: k.GetLanguage(), Sense: k.GetSense()}
}

func rootFamilyKeyToProto(k learning.RootFamilyKey) *apiv1.RootFamilyKey {
	return &apiv1.RootFamilyKey{NotebookId: k.NotebookID, Origin: k.Origin, Language: k.Language, Sense: k.Sense}
}

// GetRootFamilyOptions lists the etymology notebooks with root families to
// sort.
func (h *QuizHandler) GetRootFamilyOptions(ctx context.Context, _ *connect.Request[apiv1.GetRootFamilyOptionsRequest]) (*connect.Response[apiv1.GetRootFamilyOptionsResponse], error) {
	userID, _ := auth.UserIDFromContext(ctx)
	opts, err := h.svc.RootFamilyOptions(ctx, userID)
	if err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyOptionsFailed, err)
	}
	res := &apiv1.GetRootFamilyOptionsResponse{}
	for _, n := range opts.Notebooks {
		nb := &apiv1.RootFamilyNotebook{
			NotebookId: n.NotebookID, Name: n.Name, FamilyCount: int32(n.FamilyCount), DueFamilyCount: int32(n.DueFamilyCount),
			UnsortableFamilyCount: int32(n.UnsortableFamilyCount),
		}
		for _, sec := range n.Sections {
			nb.Sections = append(nb.Sections, &apiv1.RootFamilySection{
				Title: sec.Title, FamilyCount: int32(sec.FamilyCount), DueFamilyCount: int32(sec.DueFamilyCount),
			})
		}
		res.Notebooks = append(res.Notebooks, nb)
	}
	return connect.NewResponse(res), nil
}

// StartRootFamilyQuiz composes the session's rounds. Nothing is kept on the
// server: each round carries its families, and Submit re-resolves them.
func (h *QuizHandler) StartRootFamilyQuiz(ctx context.Context, req *connect.Request[apiv1.StartRootFamilyQuizRequest]) (*connect.Response[apiv1.StartRootFamilyQuizResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	sections := make(map[string][]string)
	for _, ns := range req.Msg.GetNotebookSections() {
		sections[ns.GetNotebookId()] = append(sections[ns.GetNotebookId()], ns.GetSectionTitles()...)
	}
	rounds, err := h.svc.StartRootFamilyQuiz(ctx, userID, req.Msg.GetNotebookIds(), sections, rng)
	if err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyStartFailed, err, "notebook_ids", req.Msg.GetNotebookIds())
	}
	res := &apiv1.StartRootFamilyQuizResponse{}
	for _, r := range rounds {
		res.Rounds = append(res.Rounds, rootFamilyRoundToProto(r))
	}
	return connect.NewResponse(res), nil
}

// SubmitRootFamilyRound grades one round and saves one result per target
// family; the round's companions are graded for display only.
func (h *QuizHandler) SubmitRootFamilyRound(ctx context.Context, req *connect.Request[apiv1.SubmitRootFamilyRoundRequest]) (*connect.Response[apiv1.SubmitRootFamilyRoundResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	sub := rootFamilySubmissionFromProto(req.Msg.GetFamilies(), req.Msg.GetGroups(), req.Msg.GetNotRelated())
	for _, k := range req.Msg.GetTargets() {
		sub.Targets = append(sub.Targets, rootFamilyKeyFromProto(k))
	}
	result, err := h.svc.SubmitRootFamilyRound(ctx, userID, sub)
	if err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyRoundFailed, err,
			"families", rootFamilyKeyStrings(sub.Families), "targets", rootFamilyKeyStrings(sub.Targets))
	}
	families, lookAlikes := rootFamilyRoundResultToProto(result)
	return connect.NewResponse(&apiv1.SubmitRootFamilyRoundResponse{Families: families, LookAlikes: lookAlikes}), nil
}

func rootFamilyKeysFromProto(keys []*apiv1.RootFamilyKey) []learning.RootFamilyKey {
	out := make([]learning.RootFamilyKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, rootFamilyKeyFromProto(k))
	}
	return out
}

func rootFamilySubmissionFromProto(keys []*apiv1.RootFamilyKey, groups []*apiv1.RootFamilyGroup, notRelated []string) quiz.RootFamilySubmission {
	sub := quiz.RootFamilySubmission{Families: rootFamilyKeysFromProto(keys), NotRelated: notRelated}
	for _, g := range groups {
		sub.Groups = append(sub.Groups, quiz.RootFamilyGroup{Words: g.GetWords(), Meaning: g.GetMeaning()})
	}
	return sub
}

func rootFamilyKeyStrings(keys []learning.RootFamilyKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Canonical()
	}
	return out
}

func rootFamilyRoundResultToProto(result quiz.RootFamilyRoundResult) ([]*apiv1.RootFamilyResult, []*apiv1.RootFamilyLookAlikeResult) {
	var families []*apiv1.RootFamilyResult
	for _, r := range result.Families {
		pr := &apiv1.RootFamilyResult{
			Key:             rootFamilyKeyToProto(r.Family.Key),
			Origin:          r.Family.Origin,
			Language:        r.Family.Language,
			Meaning:         r.Family.Meaning,
			Note:            r.Family.Note,
			EnglishForms:    r.Family.EnglishForms,
			Forms:           r.Family.Forms,
			SortedCorrectly: r.SortedCorrectly,
			MeaningCorrect:  r.MeaningCorrect,
			Correct:         r.Correct,
			MeaningAnswer:   r.MeaningAnswer,
			MeaningReason:   r.MeaningReason,
			MatchedGroup:    int32(r.MatchedGroup + 1),
			LearnedAt:       r.LearnedAt,
			NextReviewDate:  r.NextReviewDate,
			AttemptId:       r.AttemptID,
			Counted:         r.Counted,
			FieldSources:    resolvedFieldSourcesToProto(r.Family.FieldSources),
		}
		for _, m := range r.Members {
			pr.Members = append(pr.Members, &apiv1.RootFamilyMemberResult{
				Word: m.Word, Meaning: m.Meaning, Note: m.Note, InRound: m.InRound, PlacedCorrectly: m.PlacedCorrectly, PlacedGroup: int32(m.PlacedGroup + 1),
				Parts: wordOriginPartsToProto(m.Parts),
			})
		}
		families = append(families, pr)
	}
	var lookAlikes []*apiv1.RootFamilyLookAlikeResult
	for _, la := range result.LookAlikes {
		lookAlikes = append(lookAlikes, &apiv1.RootFamilyLookAlikeResult{
			Word: la.Word, Note: la.Note, LooksLike: la.LooksLike, PlacedCorrectly: la.PlacedCorrectly, PlacedGroup: int32(la.PlacedGroup + 1),
		})
	}
	return families, lookAlikes
}

func rootFamilyRoundToProto(r quiz.RootFamilyRound) *apiv1.RootFamilyRound {
	pr := &apiv1.RootFamilyRound{Words: r.Words, HasNotRelatedGroup: r.HasLookAlikes}
	for _, k := range r.Families {
		pr.Families = append(pr.Families, rootFamilyKeyToProto(k))
	}
	for _, k := range r.Targets {
		pr.Targets = append(pr.Targets, rootFamilyKeyToProto(k))
	}
	return pr
}

// ExcludeRootFamily stops quizzing one family.
func (h *QuizHandler) ExcludeRootFamily(ctx context.Context, req *connect.Request[apiv1.ExcludeRootFamilyRequest]) (*connect.Response[apiv1.ExcludeRootFamilyResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	key := rootFamilyKeyFromProto(req.Msg.GetKey())
	if err := h.svc.ExcludeRootFamily(ctx, userID, key); err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyExcludeFailed, err, "family", key.Canonical())
	}
	return connect.NewResponse(&apiv1.ExcludeRootFamilyResponse{}), nil
}

// ResumeRootFamily makes an excluded family quizzable again.
func (h *QuizHandler) ResumeRootFamily(ctx context.Context, req *connect.Request[apiv1.ResumeRootFamilyRequest]) (*connect.Response[apiv1.ResumeRootFamilyResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	key := rootFamilyKeyFromProto(req.Msg.GetKey())
	if err := h.svc.ResumeRootFamily(ctx, userID, key); err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyResumeFailed, err, "family", key.Canonical())
	}
	return connect.NewResponse(&apiv1.ResumeRootFamilyResponse{}), nil
}

// ListExcludedRootFamilies returns one page of an etymology notebook's
// excluded root families, newest exclusion first, with their total.
func (h *QuizHandler) ListExcludedRootFamilies(ctx context.Context, req *connect.Request[apiv1.ListExcludedRootFamiliesRequest]) (*connect.Response[apiv1.ListExcludedRootFamiliesResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	page, err := h.svc.ExcludedRootFamilies(ctx, userID, req.Msg.GetNotebookId(), int(req.Msg.GetPageSize()), int(req.Msg.GetOffset()))
	if err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyExcludedFailed, err,
			"notebook_id", req.Msg.GetNotebookId(), "page_size", req.Msg.GetPageSize(), "offset", req.Msg.GetOffset())
	}
	res := &apiv1.ListExcludedRootFamiliesResponse{TotalCount: int32(page.Total)}
	for _, f := range page.Families {
		res.Families = append(res.Families, &apiv1.RootFamilySummary{
			Key: rootFamilyKeyToProto(f.Key), NotebookName: page.NotebookName, Meaning: f.Meaning, EnglishForms: f.EnglishForms,
		})
	}
	return connect.NewResponse(res), nil
}

// OverrideRootFamilyMeaning marks the meaning of one saved Roots quiz result
// correct or incorrect (never its sort) and returns the values it had before.
func (h *QuizHandler) OverrideRootFamilyMeaning(ctx context.Context, req *connect.Request[apiv1.OverrideRootFamilyMeaningRequest]) (*connect.Response[apiv1.OverrideRootFamilyMeaningResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	res, err := h.svc.OverrideRootFamilyMeaning(ctx, userID, req.Msg.GetAttemptId(), req.Msg.GetMarkCorrect())
	if err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyMarkFailed, err, "attempt_id", req.Msg.GetAttemptId(), "mark_correct", req.Msg.GetMarkCorrect())
	}
	return connect.NewResponse(&apiv1.OverrideRootFamilyMeaningResponse{
		SortedCorrectly: res.SortedCorrectly,
		MeaningCorrect:  res.MeaningCorrect,
		Correct:         res.Correct,
		NextReviewDate:  res.NextReviewDate,
		Original: &apiv1.RootFamilyOverrideValues{
			MeaningCorrect: res.Original.MeaningCorrect,
			Status:         res.Original.Status,
			Quality:        int32(res.Original.Quality),
			IntervalDays:   int32(res.Original.IntervalDays),
		},
	}), nil
}

// UndoRootFamilyOverride restores a marked result's previous values.
func (h *QuizHandler) UndoRootFamilyOverride(ctx context.Context, req *connect.Request[apiv1.UndoRootFamilyOverrideRequest]) (*connect.Response[apiv1.UndoRootFamilyOverrideResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	o := req.Msg.GetOriginal()
	res, err := h.svc.UndoRootFamilyOverride(ctx, userID, req.Msg.GetAttemptId(), learning.RootFamilyLogValues{
		MeaningCorrect: o.GetMeaningCorrect(), Status: o.GetStatus(), Quality: int(o.GetQuality()), IntervalDays: int(o.GetIntervalDays()),
	})
	if err != nil {
		return nil, rootFamilyError(ctx, msgRootFamilyUndoFailed, err, "attempt_id", req.Msg.GetAttemptId())
	}
	return connect.NewResponse(&apiv1.UndoRootFamilyOverrideResponse{
		SortedCorrectly: res.SortedCorrectly,
		MeaningCorrect:  res.MeaningCorrect,
		Correct:         res.Correct,
		NextReviewDate:  res.NextReviewDate,
	}), nil
}
