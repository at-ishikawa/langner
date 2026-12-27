package server

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"

	"connectrpc.com/connect"
	"golang.org/x/sync/errgroup"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// grammarBlankID derives a STABLE note_id from a blank's identity (notebook,
// entry, correction sense, mistaken span), so the same blank always hashes to
// the same id. The submit path re-resolves by this id on a cold/different
// serverless instance (rebuild the posts, re-hash, match) instead of relying on
// the in-memory grammarStore — the same stateless scheme relearn uses.
func grammarBlankID(notebookID, entryID string, blank quiz.GrammarBlank) int64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, notebookID)
	_, _ = io.WriteString(h, "\x1f")
	_, _ = io.WriteString(h, entryID)
	_, _ = io.WriteString(h, "\x1f")
	_, _ = io.WriteString(h, blank.SenseID)
	_, _ = io.WriteString(h, "\x1f")
	_, _ = io.WriteString(h, blank.Incorrect)
	return int64(h.Sum64() >> 1)
}

// resolveGrammarBlank returns the context for a submitted blank. Store-first
// (warm instance), else re-resolve statelessly: rebuild every grammar post for
// the user and re-hash to find the blank whose grammarBlankID matches. The
// error is coded (apperr) and its detail says why no blank was found.
func (h *QuizHandler) resolveGrammarBlank(userID, noteID int64) (grammarBlankCtx, error) {
	h.mu.Lock()
	bc, ok := h.grammarStore[noteID]
	h.mu.Unlock()
	if ok {
		return bc, nil
	}
	posts, err := h.svc.LoadAllGrammarPosts(userID)
	if err != nil {
		return grammarBlankCtx{}, apperr.Errorf(apperr.SaveJournalsLoadFailed, "load grammar posts to find blank %d: %w", noteID, err)
	}
	for _, p := range posts {
		for _, b := range p.Blanks {
			if grammarBlankID(p.NotebookID, p.EntryID, b) == noteID {
				return grammarBlankCtx{
					notebookID:   p.NotebookID,
					notebookName: p.NotebookName,
					entryID:      p.EntryID,
					content:      p.Content,
					blank:        b,
				}, nil
			}
		}
	}
	return grammarBlankCtx{}, apperr.Errorf(apperr.SaveGrammarMistakeGone, "blank %d is in no grammar store and matches no due grammar mistake", noteID)
}

// grammarBlankCtx is everything the handler needs to grade, save, and override
// one blank, kept per ephemeral note_id for the current session.
type grammarBlankCtx struct {
	notebookID   string
	notebookName string
	entryID      string
	content      string
	blank        quiz.GrammarBlank
}

// StartGrammarQuiz loads the due journal posts and assigns each blank an
// ephemeral note_id (the same id scheme as the vocabulary quiz) so Override /
// Skip reuse the existing RPCs.
func (h *QuizHandler) StartGrammarQuiz(
	ctx context.Context,
	req *connect.Request[apiv1.StartGrammarQuizRequest],
) (*connect.Response[apiv1.StartGrammarQuizResponse], error) {
	// Narrow to specific entries (e.g. w16, w17) when notebook_sections is set;
	// otherwise every entry of each notebook is included.
	notebookIDs, entryTitlesByID, err := resolveNotebookSections(req.Msg.GetNotebookIds(), req.Msg.GetNotebookSections())
	if err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	var posts []quiz.GrammarPost
	for _, notebookID := range notebookIDs {
		loaded, err := h.svc.LoadGrammarPosts(userID, notebookID, entryTitlesByID[notebookID])
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load grammar posts for %q: %w", notebookID, err))
		}
		posts = append(posts, loaded...)
	}

	protoPosts := make([]*apiv1.GrammarPostCard, 0, len(posts))
	h.mu.Lock()
	h.grammarStore = make(map[int64]grammarBlankCtx)
	for _, post := range posts {
		protoBlanks := make([]*apiv1.GrammarBlank, 0, len(post.Blanks))
		for _, blank := range post.Blanks {
			noteID := grammarBlankID(post.NotebookID, post.EntryID, blank)
			h.grammarStore[noteID] = grammarBlankCtx{
				notebookID:   post.NotebookID,
				notebookName: post.NotebookName,
				entryID:      post.EntryID,
				content:      post.Content,
				blank:        blank,
			}
			protoBlanks = append(protoBlanks, &apiv1.GrammarBlank{
				NoteId:    noteID,
				SenseId:   blank.SenseID,
				Incorrect: blank.Incorrect,
				Category:  blank.Category,
				Status:    blank.Status,
			})
		}
		protoPosts = append(protoPosts, &apiv1.GrammarPostCard{
			NotebookId: post.NotebookID,
			EntryId:    post.EntryID,
			Title:      post.Title,
			PostText:   post.Content,
			Blanks:     protoBlanks,
		})
	}
	h.mu.Unlock()

	return connect.NewResponse(&apiv1.StartGrammarQuizResponse{Posts: protoPosts}), nil
}

// grammarGradeConcurrency caps how many blanks in one request are graded at
// once. Most answers grade deterministically (no network); this only bounds the
// few that fall back to the LLM so a wrong-heavy post can't fan out unbounded
// model calls. The client already submits a post in small chunks, so this is a
// second, per-request ceiling.
const grammarGradeConcurrency = 8

// SubmitGrammarPost grades the blanks in one request and records each result.
// Blanks are graded concurrently (bounded) so the handful that need an LLM call
// don't serialize; results keep request order.
func (h *QuizHandler) SubmitGrammarPost(
	ctx context.Context,
	req *connect.Request[apiv1.SubmitGrammarPostRequest],
) (*connect.Response[apiv1.SubmitGrammarPostResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	answers := req.Msg.GetAnswers()
	userID, _ := auth.UserIDFromContext(ctx)

	// Resolve every blank's context up front — store-first, else stateless
	// re-resolve by the blank's stable id. An unresolvable blank must not abort
	// the whole post: it is neither graded nor saved, and its result carries
	// the reason.
	ctxs := make([]grammarBlankCtx, len(answers))
	resolveErrs := make([]error, len(answers))
	for i, a := range answers {
		ctxs[i], resolveErrs[i] = h.resolveGrammarBlank(userID, a.GetNoteId())
	}

	// Grade concurrently — the only step that may hit the LLM. Deterministic
	// matches return instantly; the bounded group keeps a wrong-heavy post from
	// fanning out unbounded model calls. Grading touches no shared state.
	grades := make([]quiz.GradeResult, len(answers))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(grammarGradeConcurrency)
	for i, a := range answers {
		if resolveErrs[i] != nil || a.GetIsSkipped() {
			grades[i] = skippedGradeResult()
			continue
		}
		group.Go(func() error {
			g, err := h.svc.GradeGrammarBlank(groupCtx, userID, ctxs[i].content, ctxs[i].blank, a.GetAnswer(), a.GetResponseTimeMs())
			if err != nil {
				return err
			}
			grades[i] = g
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, mapGradeError(err)
	}

	// Save sequentially — writes go through the learning repository, so keep
	// them serialized and in order. The user's review schedule is looked up
	// once for the whole post.
	ctx = h.svc.IntervalSchedules().WithCalculator(ctx, userID)
	results := make([]*apiv1.GrammarBlankResult, len(answers))
	for i, a := range answers {
		if resolveErrs[i] != nil {
			results[i] = &apiv1.GrammarBlankResult{NoteId: a.GetNoteId(), Error: failureMessage(ctx, msgAnswerNotSaved, apperr.Unknown, resolveErrs[i],
				"note_id", a.GetNoteId(), "quiz_type", notebook.QuizTypeGrammar)}
			continue
		}
		bc := ctxs[i]
		saved, err := h.svc.SaveGrammarBlankInfo(ctx, userID, bc.notebookID, bc.blank.SenseID, grades[i], a.GetResponseTimeMs())
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("save grammar result: %w", err))
		}
		// For a wrong answer, surface the grader's critique of THIS answer as the
		// assessment; the authored note stays in reason. Correct/skipped answers
		// carry no assessment.
		assessment := ""
		if !a.GetIsSkipped() && !grades[i].Correct {
			assessment = grades[i].Reason
		}
		results[i] = &apiv1.GrammarBlankResult{
			NoteId:         a.GetNoteId(),
			SenseId:        bc.blank.SenseID,
			Correct:        grades[i].Correct,
			CorrectAnswer:  bc.blank.Correct,
			Incorrect:      bc.blank.Incorrect,
			Reason:         bc.blank.Reason,
			Category:       bc.blank.Category,
			NextReviewDate: saved.NextReviewDate,
			LearnedAt:      saved.LearnedAt,
			Assessment:     assessment,
			AttemptId:      saved.ID,
		}
	}
	return connect.NewResponse(&apiv1.SubmitGrammarPostResponse{Results: results}), nil
}

// ListGrammarMistakes lists a journal's grammar mistakes — both due and already
// excluded — for the standalone mistake review page (no live quiz session).
func (h *QuizHandler) ListGrammarMistakes(
	ctx context.Context,
	req *connect.Request[apiv1.ListGrammarMistakesRequest],
) (*connect.Response[apiv1.ListGrammarMistakesResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	mistakes, err := h.svc.LoadGrammarMistakes(userID, req.Msg.GetNotebookId(), req.Msg.GetSectionTitles())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("load grammar mistakes: %w", err))
	}
	protoMistakes := make([]*apiv1.GrammarMistake, 0, len(mistakes))
	for _, m := range mistakes {
		protoMistakes = append(protoMistakes, &apiv1.GrammarMistake{
			SenseId:    m.SenseID,
			EntryId:    m.EntryID,
			Title:      m.Title,
			Incorrect:  m.Incorrect,
			Correct:    m.Correct,
			Category:   m.Category,
			Reason:     m.Reason,
			Status:     m.Status,
			IsExcluded: m.IsExcluded,
		})
	}
	return connect.NewResponse(&apiv1.ListGrammarMistakesResponse{Mistakes: protoMistakes}), nil
}

// grammarMistakeCardInfo builds the canonical CardInfo that addresses one
// grammar correction's learning-history slot by its stable (notebook_id,
// sense_id): the flat "journal"-titled grammar bucket keyed by the correction
// id — the SAME slot the live grammar quiz's per-blank Exclude uses via
// resolveCardInfo, so excluding here removes the mistake from the live quiz and
// the Relearn pool (invariant L2 / U1-U2).
func grammarMistakeCardInfo(notebookID, senseID string) quiz.CardInfo {
	return quiz.CardInfo{
		NotebookName: notebookID,
		StoryTitle:   notebook.JournalStoryTitle,
		Expression:   senseID,
		ID:           senseID,
	}
}

// ExcludeGrammarMistake sets the grammar skipped_at marker for one correction,
// addressed by its stable (notebook_id, sense_id). It reuses the same
// SkipWord / SetSkippedAt path (and EnsureExpressionStubForSkip when the
// correction has no log yet) every other card's Exclude uses.
func (h *QuizHandler) ExcludeGrammarMistake(
	ctx context.Context,
	req *connect.Request[apiv1.ExcludeGrammarMistakeRequest],
) (*connect.Response[apiv1.ExcludeGrammarMistakeResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	info := grammarMistakeCardInfo(req.Msg.GetNotebookId(), req.Msg.GetSenseId())
	if err := h.svc.SkipWord(userID, info, "", []notebook.QuizType{notebook.QuizTypeGrammar}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("exclude grammar mistake: %w", err))
	}
	return connect.NewResponse(&apiv1.ExcludeGrammarMistakeResponse{}), nil
}

// ResumeGrammarMistake clears the grammar skipped_at marker for one correction,
// making it due again in the live quiz and the Relearn pool.
func (h *QuizHandler) ResumeGrammarMistake(
	ctx context.Context,
	req *connect.Request[apiv1.ResumeGrammarMistakeRequest],
) (*connect.Response[apiv1.ResumeGrammarMistakeResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	info := grammarMistakeCardInfo(req.Msg.GetNotebookId(), req.Msg.GetSenseId())
	if err := h.svc.ResumeWord(userID, info, []notebook.QuizType{notebook.QuizTypeGrammar}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("resume grammar mistake: %w", err))
	}
	return connect.NewResponse(&apiv1.ResumeGrammarMistakeResponse{}), nil
}
