package server

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math/rand"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// relearnCardID derives a stable note_id from a relearn card's identity so the
// same card always gets the same id across StartRelearn calls. Grading looks
// the card up by this id, so stability is what keeps a client's held id
// pointing at the card it was shown — even after another StartRelearn. Keyed
// by (format, notebook, entry, meaning): format separates a word failed in
// several quiz types, and meaning separates two same-spelling senses
// (homographs) that share an entry. The sign bit is masked off so the id is a
// non-negative int64.
//
// Grammar cards fold in the corrected span (Incorrect) as well: a single
// rendered post can hold two DISTINCT corrections whose senseIDs collide (a
// duplicate explicit `id:`, or two titles that slugify alike), which would
// otherwise share an Entry (== senseID) and an empty Meaning and so hash to the
// SAME note_id — collapsing both blanks onto one store entry and one frontend
// key, so grading one resolved/dropped the other. The mistaken span makes each
// blank's id unique per post, matching the per-blank uniqueness the live grammar
// quiz gets from its incremental ids. Two blanks that share a senseID AND the
// same span strike the identical text in the post (the frontend cannot tell them
// apart regardless) and still fold to one card. Scoped to grammar so vocab
// de-duplication (identical words folding to one card) is unchanged.
func relearnCardID(card quiz.RelearnCard) int64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, string(card.Format))
	_, _ = io.WriteString(h, "\x1f")
	_, _ = io.WriteString(h, card.NotebookName)
	_, _ = io.WriteString(h, "\x1f")
	_, _ = io.WriteString(h, card.Entry)
	_, _ = io.WriteString(h, "\x1f")
	_, _ = io.WriteString(h, card.Meaning)
	if card.IsGrammar() {
		_, _ = io.WriteString(h, "\x1f")
		_, _ = io.WriteString(h, card.Incorrect)
	}
	if card.IsEtymology() {
		// Fold in the origin so a word grouped under an origin gets an id
		// distinct from the same word's plain recognition card, and so two words
		// that share an entry+meaning under different origins stay separate.
		_, _ = io.WriteString(h, "\x1f")
		_, _ = io.WriteString(h, card.OriginText)
	}
	return int64(h.Sum64() >> 1)
}

// What the learner sees for a failed Relearn start or root-family round,
// before the error code.
const (
	msgRelearnStartFailed           = "Couldn't load what to relearn."
	msgRelearnRootFamilyRoundFailed = "Couldn't check this round."
	msgRelearnRootFamilyRetryFailed = "Couldn't set up the retry of this round."
)

// relearnDefaultWindowHours is used when the request leaves window_hours unset
// (0). relearnMaxWindowHours is the longest look-back (30 days).
const (
	relearnDefaultWindowHours = 12
	relearnMaxWindowHours     = 720
)

// msgRelearnWindowInvalid is what the learner sees for a look-back out of range.
var msgRelearnWindowInvalid = fmt.Sprintf("Choose a look-back between 1 and %d hours.", relearnMaxWindowHours)

// relearnWindowStart is THE Relearn window rule: the start of the look-back of
// the given whole hours before now — 0 (unset) means the default, and a
// negative or larger-than-max value is RLN-104 (never clamped). Every Relearn
// path (word pool, root-family pool, and the stateless submits' "still
// missed" checks, which pass relearnMaxWindowHours) resolves its window here.
func relearnWindowStart(now time.Time, hours int32) (time.Time, error) {
	if hours == 0 {
		hours = relearnDefaultWindowHours
	}
	if hours < 0 || hours > relearnMaxWindowHours {
		return time.Time{}, apperr.Errorf(apperr.RelearnWindowInvalid, "window_hours %d is outside 1..%d", hours, relearnMaxWindowHours)
	}
	return now.Add(-time.Duration(hours) * time.Hour), nil
}

// relearnMaxWindowStart is the start of the widest Relearn window: a submit
// carries no window, so its card/family must be missed within the max window
// (a superset of whatever window the start used).
func relearnMaxWindowStart() time.Time {
	start, _ := relearnWindowStart(time.Now(), relearnMaxWindowHours)
	return start
}

// StartRelearnQuiz builds the wrong-word pool for the requested window and
// stores the resolved cards for the session. It reads learning history but
// writes nothing.
func (h *QuizHandler) StartRelearnQuiz(ctx context.Context, req *connect.Request[apiv1.StartRelearnQuizRequest]) (*connect.Response[apiv1.StartRelearnQuizResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	hours := req.Msg.GetWindowHours()
	windowStart, err := relearnWindowStart(time.Now(), hours)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(failureMessage(ctx, msgRelearnWindowInvalid, apperr.RelearnWindowInvalid, err, "window_hours", hours)))
	}
	userID, _ := auth.UserIDFromContext(ctx)

	cards, err := h.svc.LoadRelearnPool(userID, windowStart)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New(failureMessage(ctx, msgRelearnStartFailed, apperr.RelearnPoolLoadFailed, err, "window_hours", hours)))
	}
	// Root families missed in the Roots quiz are re-drilled too, each as a
	// Roots round (quiz.LoadRelearnRootFamilies); like the cards they carry
	// everything submit needs, so nothing is kept on the server for them.
	rootFamilies, err := h.svc.LoadRelearnRootFamilies(ctx, userID, windowStart, rand.New(rand.NewSource(time.Now().UnixNano())))
	if err != nil {
		return nil, rootFamilyError(ctx, msgRelearnStartFailed, err, "window_hours", hours)
	}

	fresh := make(map[int64]quiz.RelearnCard, len(cards))
	protoCards := make([]*apiv1.RelearnCard, 0, len(cards))
	for _, card := range cards {
		noteID := relearnCardID(card)
		fresh[noteID] = card
		examples := examplesToProto(card.Examples)
		if relearnAsksForWord(card) {
			// The answer is the word; an example's ref or link often is too.
			for _, ex := range examples {
				ex.Source = nil
			}
		}
		var contexts []*apiv1.ContextSentence
		for _, c := range card.Contexts {
			contexts = append(contexts, &apiv1.ContextSentence{Context: c.Context, MaskedContext: c.MaskedContext})
		}
		var relatedWords []*apiv1.OriginFamilyMember
		for _, m := range card.RelatedWords {
			relatedWords = append(relatedWords, &apiv1.OriginFamilyMember{Word: m.Word, Meaning: m.Meaning})
		}
		protoCards = append(protoCards, &apiv1.RelearnCard{
			NoteId:          noteID,
			Entry:           card.Entry,
			SourceQuizType:  notebookQuizTypeToProto(card.Format),
			Meaning:         card.Meaning,
			Examples:        examples,
			Contexts:        contexts,
			Type:            card.OriginType,
			Language:        card.Language,
			Content:         card.Content,
			Incorrect:       card.Incorrect,
			OriginText:      card.OriginText,
			OriginMeaning:   card.OriginMeaning,
			NotebookName:    card.NotebookName,
			EnglishForms:    card.EnglishForms,
			OriginDirection: notebookQuizTypeToProto(card.Direction),
			RelatedWords:    relatedWords,
		})
	}

	// Merge into the shared store rather than replacing it. note_id is now a
	// stable hash of the card's content (relearnCardID), so a client that is
	// still holding cards from an earlier StartRelearn — another browser tab,
	// or re-entering the session within the window — submits an id that still
	// resolves to the same card. The previous code replaced the store and
	// handed out sequential ids assigned in random map-iteration order, so a
	// re-start silently repointed a note_id at a different card: the learner
	// saw one word's prompt but was graded against, and shown the meaning of,
	// another. Merging keeps every issued id valid; the pool is small
	// (recent wrong words) so unbounded growth is not a concern.
	h.mu.Lock()
	if h.relearnStore == nil {
		h.relearnStore = make(map[int64]quiz.RelearnCard, len(fresh))
	}
	for id, card := range fresh {
		h.relearnStore[id] = card
	}
	h.mu.Unlock()

	return connect.NewResponse(&apiv1.StartRelearnQuizResponse{
		Cards:                   protoCards,
		UndrillableRootFamilies: int32(len(rootFamilies.Undrillable)),
		RootFamilyRounds:        relearnRootFamilyRoundsToProto(rootFamilies.Rounds),
	}), nil
}

func relearnRootFamilyRoundsToProto(rounds []quiz.RelearnRootFamilyRound) []*apiv1.RelearnRootFamilyRound {
	var out []*apiv1.RelearnRootFamilyRound
	for _, r := range rounds {
		pr := &apiv1.RelearnRootFamilyRound{Round: rootFamilyRoundToProto(r.Round), NotebookNames: r.NotebookNames}
		for _, k := range r.Targets {
			pr.Targets = append(pr.Targets, rootFamilyKeyToProto(k))
		}
		out = append(out, pr)
	}
	return out
}

// SubmitRelearnRootFamilyRound grades a Relearn root-family round with the
// Roots quiz's grading and records NOTHING. The round carries its families,
// so any server instance re-resolves it; the families are checked against the
// recently missed ones over the MAX window (the request carries no window),
// mirroring resolveRelearnCard.
func (h *QuizHandler) SubmitRelearnRootFamilyRound(ctx context.Context, req *connect.Request[apiv1.SubmitRelearnRootFamilyRoundRequest]) (*connect.Response[apiv1.SubmitRelearnRootFamilyRoundResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	sub := rootFamilySubmissionFromProto(req.Msg.GetFamilies(), req.Msg.GetGroups(), req.Msg.GetNotRelated())
	result, err := h.svc.SubmitRelearnRootFamilyRound(ctx, userID, sub, relearnMaxWindowStart())
	if err != nil {
		return nil, rootFamilyError(ctx, msgRelearnRootFamilyRoundFailed, err, "families", rootFamilyKeyStrings(sub.Families))
	}
	families, lookAlikes := rootFamilyRoundResultToProto(result)
	return connect.NewResponse(&apiv1.SubmitRelearnRootFamilyRoundResponse{Families: families, LookAlikes: lookAlikes}), nil
}

// RetryRelearnRootFamilies composes fresh rounds for a Relearn round's wrong
// targets (quiz.RetryRelearnRootFamilies); nothing is saved.
func (h *QuizHandler) RetryRelearnRootFamilies(ctx context.Context, req *connect.Request[apiv1.RetryRelearnRootFamiliesRequest]) (*connect.Response[apiv1.RetryRelearnRootFamiliesResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	hours := req.Msg.GetWindowHours()
	windowStart, err := relearnWindowStart(time.Now(), hours)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(failureMessage(ctx, msgRelearnWindowInvalid, apperr.RelearnWindowInvalid, err, "window_hours", hours)))
	}
	targets := rootFamilyKeysFromProto(req.Msg.GetTargets())
	out, err := h.svc.RetryRelearnRootFamilies(ctx, userID, targets, rootFamilyKeysFromProto(req.Msg.GetAvoid()), windowStart, rand.New(rand.NewSource(time.Now().UnixNano())))
	if err != nil {
		return nil, rootFamilyError(ctx, msgRelearnRootFamilyRetryFailed, err, "targets", rootFamilyKeyStrings(targets))
	}
	return connect.NewResponse(&apiv1.RetryRelearnRootFamiliesResponse{Rounds: relearnRootFamilyRoundsToProto(out.Rounds)}), nil
}

// resolveRelearnCard returns the relearn card a submit refers to. Store-first
// (warm instance), else it re-resolves STATELESSLY: relearnCardID is a stable
// content hash, so rebuilding the pool on any instance and re-hashing finds the
// same card — the serverless fix (start and submit can hit different instances).
// The pool is rebuilt over the MAX window so it is a superset of whatever window
// StartRelearnQuiz used (the submit request carries no window). The error is
// coded (apperr) and its detail says why no card was found.
func (h *QuizHandler) resolveRelearnCard(ctx context.Context, userID, noteID int64) (quiz.RelearnCard, error) {
	h.mu.Lock()
	card, ok := h.relearnStore[noteID]
	h.mu.Unlock()
	if ok {
		return card, nil
	}
	cards, err := h.svc.LoadRelearnPool(userID, relearnMaxWindowStart())
	if err != nil {
		return quiz.RelearnCard{}, apperr.Errorf(apperr.RelearnPoolLoadFailed, "load relearn pool to find card %d: %w", noteID, err)
	}
	for _, c := range cards {
		if relearnCardID(c) == noteID {
			return c, nil
		}
	}
	return quiz.RelearnCard{}, apperr.Errorf(apperr.RelearnCardGone, "relearn card %d is in no relearn store and not in the relearn pool", noteID)
}

// SubmitRelearnAnswer grades one relearn answer. It records NOTHING: it calls
// only the pure meaning graders and writes no state at all — not learning
// history and not any relearn-local marker. Relearn is repeatable, so a word
// stays in the pool until it ages out of the window or is fixed in a real quiz.
// It never touches Save*, UpdateLog, or GetLatestLearnedInfo, and the response
// carries no next_review_date / learned_at.
func (h *QuizHandler) SubmitRelearnAnswer(ctx context.Context, req *connect.Request[apiv1.SubmitRelearnAnswerRequest]) (*connect.Response[apiv1.SubmitRelearnAnswerResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	userID, _ := auth.UserIDFromContext(ctx)
	card, err := h.resolveRelearnCard(ctx, userID, req.Msg.GetNoteId())
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New(failureMessage(ctx, msgAnswerNotChecked, apperr.Unknown, err, "note_id", req.Msg.GetNoteId())))
	}

	grade, err := h.gradeRelearn(ctx, userID, card, req.Msg.GetAnswer(), req.Msg.GetResponseTimeMs(), req.Msg.GetIsSkipped())
	if err != nil {
		return nil, relearnGradeError(ctx, err, "note_id", req.Msg.GetNoteId())
	}

	return connect.NewResponse(h.buildRelearnResponse(ctx, card, grade)), nil
}

// BatchSubmitRelearnAnswers grades a batch of relearn answers. Grading runs in
// parallel. Like the single-shot path it writes no state.
func (h *QuizHandler) BatchSubmitRelearnAnswers(ctx context.Context, req *connect.Request[apiv1.BatchSubmitRelearnAnswersRequest]) (*connect.Response[apiv1.BatchSubmitRelearnAnswersResponse], error) {
	if err := validateRequest(req.Msg); err != nil {
		return nil, err
	}
	answers := req.Msg.GetAnswers()
	userID, _ := auth.UserIDFromContext(ctx)

	// An unresolvable answer must not abort the batch: it is not graded, and
	// its response carries the reason.
	cards := make([]quiz.RelearnCard, len(answers))
	resolveErrs := make([]error, len(answers))
	for i, a := range answers {
		cards[i], resolveErrs[i] = h.resolveRelearnCard(ctx, userID, a.GetNoteId())
	}

	grades, err := parallelGrade(ctx, answers, func(i int) (quiz.GradeResult, error) {
		if resolveErrs[i] != nil {
			return skippedGradeResult(), nil
		}
		return h.gradeRelearn(ctx, userID, cards[i], answers[i].GetAnswer(), answers[i].GetResponseTimeMs(), answers[i].GetIsSkipped())
	})
	if err != nil {
		return nil, relearnGradeError(ctx, err)
	}

	responses := make([]*apiv1.SubmitRelearnAnswerResponse, len(answers))
	for i := range answers {
		if resolveErrs[i] != nil {
			responses[i] = &apiv1.SubmitRelearnAnswerResponse{Error: failureMessage(ctx, msgAnswerNotChecked, apperr.Unknown, resolveErrs[i], "note_id", answers[i].GetNoteId())}
			continue
		}
		responses[i] = h.buildRelearnResponse(ctx, cards[i], grades[i])
	}
	return connect.NewResponse(&apiv1.BatchSubmitRelearnAnswersResponse{Responses: responses}), nil
}

// gradeRelearn dispatches to the pure grader that matches the card's Format, so
// each word is graded in the direction it was failed in. A skip is graded as
// wrong without calling the grader (same as the other quizzes). userID selects
// whose LLM credential backs the grade (resolved per call).
func (h *QuizHandler) gradeRelearn(ctx context.Context, userID int64, card quiz.RelearnCard, answer string, responseTimeMs int64, skipped bool) (quiz.GradeResult, error) {
	if skipped {
		return skippedGradeResult(), nil
	}
	switch card.Format {
	case notebook.QuizTypeReverse:
		return h.svc.GradeReverseAnswer(ctx, userID, card.ReverseCard(), answer, responseTimeMs)
	case notebook.QuizTypeGrammar:
		return h.svc.GradeGrammarBlank(ctx, userID, card.Content, card.GrammarCard(), answer, responseTimeMs)
	case notebook.QuizTypeSentence:
		// A Word → Sentence miss is graded by the same grader as the quiz; a
		// failure carries its SNT code (relearnGradeError).
		grade, err := h.svc.GradeSentenceAnswer(ctx, userID, card.VocabCard(), answer, responseTimeMs)
		if err != nil {
			return quiz.GradeResult{}, apperr.Errorf(sentenceGradeErrorCode(err), "grade relearn sentence: %w", err)
		}
		return grade, nil
	case notebook.QuizTypeEtymologyOrigin:
		// An origin family word is graded in the direction it was missed: a
		// reverse word produces the word (reverseCard), a recognition word types
		// the meaning (vocabCard). Grouping is presentation only — the grader is
		// the same one that quiz uses, so there is no second log series (L4).
		if card.Direction == notebook.QuizTypeReverse {
			return h.svc.GradeReverseAnswer(ctx, userID, card.ReverseCard(), answer, responseTimeMs)
		}
		return h.svc.GradeNotebookAnswer(ctx, userID, card.VocabCard(), answer, responseTimeMs)
	default:
		// Recognition cards grade the typed meaning against the word's own gloss.
		return h.svc.GradeNotebookAnswer(ctx, userID, card.VocabCard(), answer, responseTimeMs)
	}
}

// buildRelearnResponse assembles the feedback response: the result card plus
// the Learn-page context. It deliberately sets no next_review_date /
// learned_at (they are not fields on the message).
func (h *QuizHandler) buildRelearnResponse(ctx context.Context, card quiz.RelearnCard, grade quiz.GradeResult) *apiv1.SubmitRelearnAnswerResponse {
	resp := &apiv1.SubmitRelearnAnswerResponse{
		Correct:       grade.Correct,
		Meaning:       card.Meaning,
		Reason:        grade.Reason,
		WordDetail:    toProtoWordDetail(card.WordDetail),
		Images:        card.Images,
		ContextScenes: toProtoRelearnScenes(card.ContextScenes),
	}
	if card.IsEtymology() {
		// The origin breakdown (word_detail.origin_parts) and the literal gloss
		// already give the learner the etymology feedback; the origin header of
		// the family card is rendered on the frontend from origin_text/meaning.
		resp.Literal = card.Literal
	}
	if card.IsSentence() {
		resp.CorrectedSentence = grade.CorrectedSentence
		resp.GrammarNote = grade.GrammarNote
	}
	if card.IsGrammar() {
		gc := card.GrammarCard()
		resp.CorrectAnswer = gc.Correct
		resp.Category = gc.Category
		resp.GrammarNote = gc.Reason
	}
	return resp
}

func toProtoRelearnScenes(scenes []quiz.RelearnContextScene) []*apiv1.RelearnContextScene {
	if len(scenes) == 0 {
		return nil
	}
	out := make([]*apiv1.RelearnContextScene, 0, len(scenes))
	for _, s := range scenes {
		var conversations []*apiv1.RelearnConversationLine
		for _, c := range s.Conversations {
			conversations = append(conversations, &apiv1.RelearnConversationLine{Speaker: c.Speaker, Quote: c.Quote})
		}
		out = append(out, &apiv1.RelearnContextScene{
			NotebookName:  s.NotebookName,
			SceneTitle:    s.SceneTitle,
			Statements:    s.Statements,
			Conversations: conversations,
		})
	}
	return out
}

// notebookQuizTypeToProto is the inverse of protoQuizTypeToNotebook. It labels
// where a pooled word originally came from; the value is never persisted.
func notebookQuizTypeToProto(qt notebook.QuizType) apiv1.QuizType {
	switch qt {
	case notebook.QuizTypeReverse:
		return apiv1.QuizType_QUIZ_TYPE_REVERSE
	case notebook.QuizTypeFreeform:
		return apiv1.QuizType_QUIZ_TYPE_FREEFORM
	case notebook.QuizTypeEtymologyOrigin:
		return apiv1.QuizType_QUIZ_TYPE_ETYMOLOGY_ORIGIN
	case notebook.QuizTypeGrammar:
		return apiv1.QuizType_QUIZ_TYPE_GRAMMAR
	case notebook.QuizTypeSentence:
		return apiv1.QuizType_QUIZ_TYPE_SENTENCE
	default:
		return apiv1.QuizType_QUIZ_TYPE_STANDARD
	}
}

// relearnAsksForWord reports whether a Relearn card asks the learner for the
// word (Meaning → Word, or a word drilled that way on an origin family card).
func relearnAsksForWord(card quiz.RelearnCard) bool {
	return card.Format == notebook.QuizTypeReverse || card.Direction == notebook.QuizTypeReverse
}
