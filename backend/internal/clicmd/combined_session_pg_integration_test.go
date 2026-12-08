package clicmd

import (
	"context"
	"io"
	"os"
	"testing"

	"connectrpc.com/connect"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/bootstrap"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/database"
	"github.com/at-ishikawa/langner/internal/datasync"
	"github.com/at-ishikawa/langner/internal/inference"
	mock_inference "github.com/at-ishikawa/langner/internal/mocks/inference"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
	"github.com/at-ishikawa/langner/internal/server"
	"github.com/at-ishikawa/langner/schemas"
)

// TestCombinedSession_LivePostgres_Integration drives a Standard + Reverse
// session the way the web app runs one against langner-server in DB mode: the
// example notebooks from config.example.yml imported into Postgres, then
// GetQuizOptions (the start screen's combined count), StartQuiz +
// StartReverseQuiz{exclude_standard_due} (the two halves of the session) and
// BatchSubmitAnswers + BatchSubmitReverseAnswers (each answer to its own RPC).
//
// It asserts that a word due in both directions is asked only once (Standard),
// that the combined count equals the number of cards the session asks, and that
// each answer's log lands under its own quiz type (notebook for Standard,
// reverse for Reverse) with nothing written under the other. Mark as
// incorrect / Undo on the Reverse answer, sent with its own quiz type and
// attempt id the way the session's result cards send them, rewrite exactly that
// attempt and leave the same word's Standard attempt alone.
func TestCombinedSession_LivePostgres_Integration(t *testing.T) {
	dsn := os.Getenv("LANGNER_INTEGRATION_DB_URL")
	if dsn == "" {
		t.Skip("LANGNER_INTEGRATION_DB_URL not set")
	}
	root := findRepoRoot(t)
	oldWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(root))
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	db, err := sqlx.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())
	_, err = db.Exec(`DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`)
	require.NoError(t, err)
	require.NoError(t, database.Migrate(db, schemas.Migrations, "migrations"))

	loader, err := config.NewConfigLoader("config.example.yml")
	require.NoError(t, err)
	cfg, err := loader.Load()
	require.NoError(t, err)
	importOwner := seedIntegrationUser(t, db, "combined-session-import-owner")
	_, err = newImporterFromConfig(cfg, db, io.Discard).ImportAll(context.Background(), datasync.ImportOptions{OwnerID: importOwner})
	require.NoError(t, err)

	repos := bootstrap.BuildStateRepositories(cfg.Notebooks, cfg.Quiz, db)
	client := mock_inference.NewMockClient(gomock.NewController(t))
	// The Standard grader marks every answer correct; Reverse answers below are
	// exact words, which the deterministic matcher grades without the LLM.
	client.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req inference.AnswerMeaningsRequest) (inference.AnswerMeaningsResponse, error) {
			var answers []inference.AnswerMeaning
			for _, e := range req.Expressions {
				answers = append(answers, inference.AnswerMeaning{
					Expression:        e.Expression,
					AnswersForContext: []inference.AnswersForContext{{Correct: true, Quality: 4}},
				})
			}
			return inference.AnswerMeaningsResponse{Answers: answers}, nil
		}).AnyTimes()
	svc := quiz.NewService(cfg.Notebooks, inference.StaticResolver(client), nil, repos.Learning, cfg.Quiz)
	svc.SetHistoryStore(repos.HistoryStore)
	userID := seedIntegrationUser(t, db, "combined-session-user")
	ctx := auth.WithUserID(context.Background(), userID)
	h := server.NewQuizHandler(svc)
	h.SetNoteRepository(repos.Note)

	sections := []*apiv1.NotebookSection{{NotebookId: "two-way"}}
	startStandard := func() []*apiv1.Flashcard {
		res, err := h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookSections: sections, IncludeUnstudied: true}))
		require.NoError(t, err)
		return res.Msg.GetFlashcards()
	}
	startReverse := func() []*apiv1.ReverseFlashcard {
		res, err := h.StartReverseQuiz(ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{
			NotebookSections: sections, IncludeUnstudied: true, ExcludeStandardDue: true,
		}))
		require.NoError(t, err)
		return res.Msg.GetFlashcards()
	}
	combinedCount := func() int32 {
		res, err := h.GetQuizOptions(ctx, connect.NewRequest(&apiv1.GetQuizOptionsRequest{IncludeUnstudied: true}))
		require.NoError(t, err)
		for _, n := range res.Msg.GetNotebooks() {
			if n.GetNotebookId() == "two-way" {
				return n.GetCombinedReviewCount()
			}
		}
		t.Fatal("two-way notebook missing from quiz options")
		return 0
	}

	// Seed: "take a rain check" was learned in Standard earlier, so it is due
	// only in Reverse. Every other word is new and due both ways.
	var rainCheckID int64
	for _, c := range startStandard() {
		if c.GetEntry() == "take a rain check" {
			rainCheckID = c.GetNoteId()
		}
	}
	require.NotZero(t, rainCheckID)
	seedRes, err := h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{
		Answers: []*apiv1.SubmitAnswerRequest{{NoteId: rainCheckID, Answer: "to postpone an invitation", ResponseTimeMs: 2000, NotebookName: "two-way"}},
	}))
	require.NoError(t, err)
	rainCheckStandardAttempt := seedRes.Msg.GetResponses()[0].GetAttemptId()
	require.NotZero(t, rainCheckStandardAttempt)

	// The combined session.
	standard := startStandard()
	reverse := startReverse()
	var entries []string
	for _, c := range standard {
		entries = append(entries, c.GetEntry())
	}
	assert.ElementsMatch(t, []string{"call the shots", "make ends meet", "rack up"}, entries)
	require.Len(t, reverse, 1)
	assert.Equal(t, "to decline an invitation now but offer to accept it another time", reverse[0].GetMeaning())
	assert.Equal(t, int32(len(standard)+len(reverse)), combinedCount(), "the start screen's count is what the session asks")
	// Note ids can't tell the halves apart: the example cards are id-less, so
	// each Start numbers its cards with session ids from the same base. That is
	// why the overlap is removed server-side, by word, not in the client.

	var stdAnswers []*apiv1.SubmitAnswerRequest
	for _, c := range standard {
		stdAnswers = append(stdAnswers, &apiv1.SubmitAnswerRequest{NoteId: c.GetNoteId(), Answer: "a meaning", ResponseTimeMs: 2000, NotebookName: c.GetNotebookName()})
	}
	stdRes, err := h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{Answers: stdAnswers}))
	require.NoError(t, err)
	revRes, err := h.BatchSubmitReverseAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitReverseAnswersRequest{
		Answers: []*apiv1.SubmitReverseAnswerRequest{{NoteId: reverse[0].GetNoteId(), Answer: "take a rain check", ResponseTimeMs: 2000, NotebookName: "two-way"}},
	}))
	require.NoError(t, err)
	require.True(t, revRes.Msg.GetResponses()[0].GetCorrect())

	// Each answer is logged under its own quiz type only.
	for i, r := range stdRes.Msg.GetResponses() {
		require.True(t, r.GetCorrect())
		require.NotEmpty(t, r.GetLearnedAt(), "standard answer %d must be saved", i)
		expr := standard[i].GetEntry()
		learnedAt, _ := svc.GetLatestLearnedInfo(userID, "two-way", r.GetSenseId(), expr, notebook.QuizTypeNotebook)
		assert.NotEmpty(t, learnedAt, "%s: standard log", expr)
		learnedAt, _ = svc.GetLatestLearnedInfo(userID, "two-way", r.GetSenseId(), expr, notebook.QuizTypeReverse)
		assert.Empty(t, learnedAt, "%s: a Standard answer must not write a reverse log", expr)
	}
	rr := revRes.Msg.GetResponses()[0]
	require.NotEmpty(t, rr.GetLearnedAt())

	// The feedback and summary show an idiom's origin in both directions.
	for i, r := range stdRes.Msg.GetResponses() {
		if standard[i].GetEntry() == "call the shots" {
			assert.Equal(t, "from target shooting and billiards, where a player names each shot before taking it", r.GetWordDetail().GetOrigin(), "Word → Meaning answer")
		}
	}
	assert.Equal(t, "from baseball: fans of a game stopped by rain got a ticket stub (a rain check) to come back to a later game", rr.GetWordDetail().GetOrigin(), "Meaning → Word answer")
	learnedAt, _ := svc.GetLatestLearnedInfo(userID, "two-way", rr.GetSenseId(), rr.GetExpression(), notebook.QuizTypeReverse)
	assert.NotEmpty(t, learnedAt, "reverse log for the Reverse answer")

	// The next session: the words just answered in Standard stayed due in
	// Reverse and are asked there now; the Reverse word is due in neither.
	assert.Empty(t, startStandard())
	var nextMeanings []string
	for _, c := range startReverse() {
		nextMeanings = append(nextMeanings, c.GetMeaning())
	}
	assert.ElementsMatch(t, []string{
		"to be the person who makes the decisions",
		"to earn just enough money to pay for what you need",
		"to gradually collect a large amount of something",
	}, nextMeanings)
	assert.Equal(t, int32(3), combinedCount())

	// Mark as incorrect / Undo on the Reverse answer of "take a rain check",
	// whose Standard attempt (the seed) shares its note.
	type attemptRow struct {
		QuizType string `db:"quiz_type"`
		Status   string `db:"status"`
	}
	attempt := func(id int64) attemptRow {
		var row attemptRow
		require.NoError(t, db.GetContext(ctx, &row, `SELECT quiz_type, status FROM learning_logs WHERE id = $1`, id))
		return row
	}
	revAttempt := rr.GetAttemptId()
	require.NotZero(t, revAttempt)
	for _, r := range stdRes.Msg.GetResponses() {
		require.NotZero(t, r.GetAttemptId())
		require.NotEqual(t, revAttempt, r.GetAttemptId())
	}
	standardBefore := attempt(rainCheckStandardAttempt)
	assert.Equal(t, attemptRow{QuizType: string(notebook.QuizTypeReverse), Status: "understood"}, attempt(revAttempt))

	markIncorrect := false
	// The Reverse attempt sent as Standard is refused and changes nothing.
	_, err = h.OverrideAnswer(ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: reverse[0].GetNoteId(), SenseId: rr.GetSenseId(), QuizType: apiv1.QuizType_QUIZ_TYPE_STANDARD,
		LearnedAt: rr.GetLearnedAt(), AttemptId: revAttempt, MarkCorrect: &markIncorrect,
	}))
	require.Error(t, err)
	assert.Equal(t, "understood", attempt(revAttempt).Status)

	overrideRes, err := h.OverrideAnswer(ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: reverse[0].GetNoteId(), SenseId: rr.GetSenseId(), QuizType: apiv1.QuizType_QUIZ_TYPE_REVERSE,
		LearnedAt: rr.GetLearnedAt(), AttemptId: revAttempt, MarkCorrect: &markIncorrect,
	}))
	require.NoError(t, err)
	assert.Equal(t, "misunderstood", attempt(revAttempt).Status)
	assert.Equal(t, standardBefore, attempt(rainCheckStandardAttempt), "the Standard attempt of the same word is untouched")

	_, err = h.UndoOverrideAnswer(ctx, connect.NewRequest(&apiv1.UndoOverrideAnswerRequest{
		NoteId: reverse[0].GetNoteId(), SenseId: rr.GetSenseId(), QuizType: apiv1.QuizType_QUIZ_TYPE_REVERSE,
		LearnedAt: rr.GetLearnedAt(), AttemptId: revAttempt,
		OriginalQuality: overrideRes.Msg.GetOriginalQuality(), OriginalStatus: overrideRes.Msg.GetOriginalStatus(),
		OriginalIntervalDays: overrideRes.Msg.GetOriginalIntervalDays(),
	}))
	require.NoError(t, err)
	assert.Equal(t, "understood", attempt(revAttempt).Status)
	assert.Equal(t, standardBefore, attempt(rainCheckStandardAttempt))
}
