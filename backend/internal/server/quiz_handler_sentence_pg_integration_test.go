package server

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/bootstrap"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// sentenceNotebook is examples/flashcards/sentence-practice: "At work" (get the
// ball rolling, lose one's temper, cut corners) and "At home" (sleep on it,
// make do).
const sentenceNotebook = "sentence-practice"

// TestWordToSentence_RealConfig_PG_Integration drives Word → Sentence the way
// the web app runs it against langner-server in DB mode: config.example.yml,
// the example notebooks imported into Postgres, the DB state repositories and
// the Connect handlers, graded by the deterministic mock grader. The prior Word
// → Meaning answers are seeded through the real Word → Meaning submit.
func TestWordToSentence_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(t.Context(), f.db, "word-to-sentence", "")
	require.NoError(t, err)
	ctx := userCtx(userID)
	ids := []string{sentenceNotebook}

	startSentence := func(t *testing.T, includeUnstudied, excludeStandard, excludeReverse bool) map[string]*apiv1.SentenceCard {
		t.Helper()
		res, err := f.h.StartSentenceQuiz(ctx, connect.NewRequest(&apiv1.StartSentenceQuizRequest{
			NotebookIds: ids, IncludeUnstudied: includeUnstudied, ExcludeStandardDue: excludeStandard, ExcludeReverseDue: excludeReverse,
		}))
		require.NoError(t, err)
		cards := make(map[string]*apiv1.SentenceCard)
		for _, c := range res.Msg.GetCards() {
			cards[c.GetEntry()] = c
		}
		return cards
	}
	entries := func(cards map[string]*apiv1.SentenceCard) []string {
		var out []string
		for e := range cards {
			out = append(out, e)
		}
		return out
	}
	startStandard := func(t *testing.T, includeUnstudied bool) []string {
		t.Helper()
		res, err := f.h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: ids, IncludeUnstudied: includeUnstudied}))
		require.NoError(t, err)
		var out []string
		for _, c := range res.Msg.GetFlashcards() {
			out = append(out, c.GetEntry())
		}
		return out
	}
	summary := func(t *testing.T, includeUnstudied bool) *apiv1.NotebookSummary {
		t.Helper()
		res, err := f.h.GetQuizOptions(ctx, connect.NewRequest(&apiv1.GetQuizOptionsRequest{IncludeUnstudied: includeUnstudied}))
		require.NoError(t, err)
		for _, n := range res.Msg.GetNotebooks() {
			if n.GetNotebookId() == sentenceNotebook {
				return n
			}
		}
		t.Fatalf("%s is not in the quiz options", sentenceNotebook)
		return nil
	}
	logCount := func(t *testing.T, quizType string) int {
		return f.count(t, `SELECT count(*) FROM learning_logs WHERE user_id = $1 AND quiz_type = $2`, userID, quizType)
	}

	// No Word → Meaning answer yet: nothing is offered.
	assert.Empty(t, startSentence(t, true, false, false), "a word is offered only after a correct Word → Meaning answer")
	assert.Equal(t, int32(0), summary(t, true).GetSentenceReviewCounts().GetDue())

	// Seed through the real Word → Meaning submit: four words right, "make do"
	// wrong (a wrong Word → Meaning answer doesn't make a word eligible).
	stdStart, err := f.h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: ids, IncludeUnstudied: true}))
	require.NoError(t, err)
	require.Len(t, stdStart.Msg.GetFlashcards(), 5)
	var stdAnswers []*apiv1.SubmitAnswerRequest
	for _, c := range stdStart.Msg.GetFlashcards() {
		answer := "a meaning"
		if c.GetEntry() == "make do" {
			answer = "wrong meaning"
		}
		stdAnswers = append(stdAnswers, &apiv1.SubmitAnswerRequest{NoteId: c.GetNoteId(), Answer: answer, ResponseTimeMs: 1000, NotebookName: c.GetNotebookName()})
	}
	_, err = f.h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{Answers: stdAnswers}))
	require.NoError(t, err)
	require.Equal(t, 5, logCount(t, "notebook"))

	// The start screen's counts are what each combination of parts asks.
	eligible := []string{"get the ball rolling", "lose one's temper", "cut corners", "sleep on it"}
	due := summary(t, false).GetSentenceReviewCounts()
	assert.Equal(t, &apiv1.SentenceReviewCounts{Due: 4, WithoutStandard: 4, WithoutReverse: 4, WithoutBoth: 4}, due)
	sections := map[string]int32{}
	for _, s := range summary(t, false).GetSections() {
		sections[s.GetTitle()] = s.GetSentenceReviewCounts().GetDue()
	}
	assert.Equal(t, map[string]int32{"At work": 3, "At home": 1}, sections)
	assert.ElementsMatch(t, eligible, entries(startSentence(t, false, true, true)))
	// With unstudied words included, Meaning → Word asks every word (none has a
	// Meaning → Word answer), so a session with it asks no word in Word → Sentence.
	withUnstudied := summary(t, true).GetSentenceReviewCounts()
	assert.Equal(t, &apiv1.SentenceReviewCounts{Due: 4, WithoutStandard: 4, WithoutReverse: 0, WithoutBoth: 0}, withUnstudied)
	assert.Len(t, startSentence(t, true, true, false), int(withUnstudied.GetWithoutStandard()))
	assert.Len(t, startSentence(t, true, false, true), int(withUnstudied.GetWithoutReverse()))
	assert.Len(t, startSentence(t, true, true, true), int(withUnstudied.GetWithoutBoth()))

	// The session.
	standardBefore := startStandard(t, false)
	nonSentenceLogs := func(t *testing.T) string {
		var s string
		require.NoError(t, f.db.Get(&s, `SELECT COALESCE(string_agg(t::text, ';' ORDER BY t.id), '') FROM learning_logs t WHERE quiz_type <> 'sentence'`))
		return s
	}
	before := nonSentenceLogs(t)
	cards := startSentence(t, false, true, true)
	temper := cards["lose one's temper"]
	require.NotNil(t, temper)
	assert.Equal(t, "to suddenly become angry", temper.GetMeaning())
	require.Len(t, temper.GetExamples(), 1)
	assert.Equal(t, "lost his temper", temper.GetExamples()[0].GetHighlight())
	submit := func(entry, sentence string, skipped bool) *apiv1.SubmitSentenceAnswerRequest {
		return &apiv1.SubmitSentenceAnswerRequest{NoteId: cards[entry].GetNoteId(), Sentence: sentence, IsSkipped: skipped, ResponseTimeMs: 20000, NotebookName: cards[entry].GetNotebookName()}
	}
	res, err := f.h.BatchSubmitSentenceAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitSentenceAnswersRequest{Answers: []*apiv1.SubmitSentenceAnswerRequest{
		submit("lose one's temper", "my boss loses his temper every monday", false),
		submit("cut corners", "I learned the word cut corners today.", false),
		submit("get the ball rolling", "", true),
		submit("sleep on it", "We decided to sleep on it before signing.", false),
	}}))
	require.NoError(t, err)
	got := res.Msg.GetResponses()
	require.Len(t, got, 4)
	for _, r := range got {
		assert.Empty(t, r.GetError())
		assert.Positive(t, r.GetAttemptId(), "every answer is saved with an attempt id")
		assert.NotEmpty(t, r.GetLearnedAt())
	}
	assert.True(t, got[0].GetCorrect())
	assert.Equal(t, "lose one's temper", got[0].GetEntry())
	assert.Equal(t, "My boss loses his temper every monday.", got[0].GetCorrectedSentence(), "grammar is corrected")
	assert.NotEmpty(t, got[0].GetGrammarNote())
	assert.Equal(t, "lost his temper", got[0].GetExamples()[0].GetHighlight(), "the model sentence comes with the answer")
	assert.False(t, got[1].GetCorrect(), "a meta-sentence doesn't use the word")
	assert.False(t, got[2].GetCorrect(), "Don't know is a miss")
	assert.True(t, got[3].GetCorrect())

	// One log per answer, under the sentence series; Word → Meaning untouched.
	assert.Equal(t, 4, logCount(t, "sentence"))
	assert.Equal(t, before, nonSentenceLogs(t), "a sentence answer never writes or changes a Word → Meaning log")
	assert.ElementsMatch(t, standardBefore, startStandard(t, false), "Word → Meaning progress is untouched")
	assert.ElementsMatch(t, []string{"cut corners", "get the ball rolling"}, entries(startSentence(t, false, false, false)),
		"the misses stay due; the right answers are scheduled")

	// Relearn re-drills the misses as Word → Sentence cards and saves nothing.
	relearnSentence := func(t *testing.T) map[string]*apiv1.RelearnCard {
		t.Helper()
		start, err := f.h.StartRelearnQuiz(ctx, connect.NewRequest(&apiv1.StartRelearnQuizRequest{WindowHours: 24}))
		require.NoError(t, err)
		out := map[string]*apiv1.RelearnCard{}
		for _, c := range start.Msg.GetCards() {
			if c.GetSourceQuizType() == apiv1.QuizType_QUIZ_TYPE_SENTENCE {
				out[c.GetEntry()] = c
			}
		}
		return out
	}
	pool := relearnSentence(t)
	require.Contains(t, pool, "get the ball rolling")
	require.Contains(t, pool, "cut corners")
	assert.Len(t, pool, 2)
	ballRolling := pool["get the ball rolling"]
	assert.Equal(t, "to start an activity or a process", ballRolling.GetMeaning())
	require.NotEmpty(t, ballRolling.GetExamples())
	assert.Equal(t, "get the ball rolling", ballRolling.GetExamples()[0].GetHighlight())
	logsBefore := f.count(t, `SELECT count(*) FROM learning_logs`)
	relearnRes, err := f.h.SubmitRelearnAnswer(ctx, connect.NewRequest(&apiv1.SubmitRelearnAnswerRequest{
		NoteId: ballRolling.GetNoteId(), Answer: "let's get the ball rolling with a short plan",
	}))
	require.NoError(t, err)
	assert.True(t, relearnRes.Msg.GetCorrect())
	assert.Equal(t, "Let's get the ball rolling with a short plan.", relearnRes.Msg.GetCorrectedSentence())
	assert.NotEmpty(t, relearnRes.Msg.GetGrammarNote())
	assert.Equal(t, logsBefore, f.count(t, `SELECT count(*) FROM learning_logs`), "Relearn saves nothing")

	// Mark as correct / Undo rewrite exactly the attempt, by its id.
	corners := got[1].GetAttemptId()
	markCorrect := true
	_, err = f.h.OverrideAnswer(ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: cards["cut corners"].GetNoteId(), QuizType: apiv1.QuizType_QUIZ_TYPE_STANDARD, LearnedAt: got[1].GetLearnedAt(),
		AttemptId: corners, MarkCorrect: &markCorrect,
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "(Error OVR-110)", "a sentence attempt can't be overridden as Word → Meaning")
	ovr, err := f.h.OverrideAnswer(ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: cards["cut corners"].GetNoteId(), QuizType: apiv1.QuizType_QUIZ_TYPE_SENTENCE, LearnedAt: got[1].GetLearnedAt(),
		AttemptId: corners, MarkCorrect: &markCorrect,
	}))
	require.NoError(t, err)
	assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM learning_logs WHERE id = $1 AND status = 'understood' AND quiz_type = 'sentence'`, corners))
	assert.ElementsMatch(t, []string{"get the ball rolling"}, entries(startSentence(t, false, false, false)))
	assert.NotContains(t, relearnSentence(t), "cut corners", "a word marked correct leaves Relearn")
	assert.Equal(t, before, nonSentenceLogs(t))
	_, err = f.h.UndoOverrideAnswer(ctx, connect.NewRequest(&apiv1.UndoOverrideAnswerRequest{
		NoteId: cards["cut corners"].GetNoteId(), QuizType: apiv1.QuizType_QUIZ_TYPE_SENTENCE, LearnedAt: got[1].GetLearnedAt(), AttemptId: corners,
		OriginalQuality: ovr.Msg.GetOriginalQuality(), OriginalStatus: ovr.Msg.GetOriginalStatus(), OriginalIntervalDays: ovr.Msg.GetOriginalIntervalDays(),
	}))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"cut corners", "get the ball rolling"}, entries(startSentence(t, false, false, false)))

	// Exclude drops the word from Word → Sentence (and its Relearn) only.
	_, err = f.h.SkipWord(ctx, connect.NewRequest(&apiv1.SkipWordRequest{
		NoteId: cards["get the ball rolling"].GetNoteId(), QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_SENTENCE},
	}))
	require.NoError(t, err)
	assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM note_skip_flags WHERE user_id = $1 AND quiz_type = 'sentence'`, userID))
	assert.ElementsMatch(t, []string{"cut corners"}, entries(startSentence(t, false, false, false)))
	assert.NotContains(t, relearnSentence(t), "get the ball rolling")
	assert.Contains(t, startStandard(t, true), "make do", "Word → Meaning is not excluded")

	// A grading failure is coded and saves nothing: no key to grade with.
	repos := bootstrap.BuildStateRepositories(f.cfg.Notebooks, f.cfg.Quiz, f.db)
	noKey := quiz.NewService(f.cfg.Notebooks, inference.StaticResolver(nil), map[string]rapidapi.Response{}, repos.Learning, f.cfg.Quiz)
	noKey.SetHistoryStore(repos.HistoryStore)
	noKey.SetSkipStores(repos.SkipFlags, repos.Note, repos.Origin)
	noKey.SetContent(notebook.NewContentRepository(f.db), nil)
	noKey.SetNotebookACL(repos.ACL)
	h := NewQuizHandler(noKey)
	h.SetNoteRepository(repos.Note)
	sentenceLogs := logCount(t, "sentence")
	_, err = h.BatchSubmitSentenceAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitSentenceAnswersRequest{Answers: []*apiv1.SubmitSentenceAnswerRequest{
		submit("cut corners", "They cut corners on the new bridge.", false),
	}}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "Couldn't check your sentences. Add an LLM API key in Settings to grade answers. (Error SNT-103)")
	assert.Equal(t, sentenceLogs, logCount(t, "sentence"))
}
