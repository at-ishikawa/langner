package clicmd

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
	"github.com/at-ishikawa/langner/internal/server"
)

// inRelearn reports whether Relearn offers the word in quizType, read the way
// StartRelearnQuiz reads it.
func (e *overrideIntervalEnv) inRelearn(word string, quizType notebook.QuizType) bool {
	cards, err := e.svc.LoadRelearnPool(e.userID, time.Now().AddDate(0, 0, -7))
	require.NoError(e.t, err)
	for _, c := range cards {
		if c.Format != quizType {
			continue
		}
		vc, rc := c.VocabCard(), c.ReverseCard()
		for _, w := range []string{c.Entry, vc.Entry, vc.OriginalEntry, rc.Expression, rc.AltForm} {
			if w == word {
				return true
			}
		}
	}
	return false
}

// seedIn records an answer to the word of book through the real write path
// (Service.Save*Result), like the quiz does.
func (e *overrideIntervalEnv) seedIn(book, word string, quizType notebook.QuizType, correct bool) {
	e.t.Helper()
	grade := quiz.GradeResult{Correct: correct, Quality: 1}
	if correct {
		grade.Quality = 4
	}
	switch quizType {
	case notebook.QuizTypeReverse:
		cards, err := e.svc.LoadReverseCards(e.userID, []string{book}, false, true, nil)
		require.NoError(e.t, err)
		for _, c := range cards {
			if c.Expression == word || c.AltForm == word {
				require.NoError(e.t, e.svc.SaveReverseResult(e.ctx, e.userID, c, grade, 1000))
				return
			}
		}
	case notebook.QuizTypeFreeform:
		cards, err := e.svc.LoadAllWords(e.userID)
		require.NoError(e.t, err)
		for _, c := range cards {
			if c.NotebookName == book && (c.Expression == word || c.OriginalExpression == word) {
				require.NoError(e.t, e.svc.SaveFreeformResult(e.ctx, e.userID, c, quiz.FreeformGradeResult{Correct: correct, Quality: grade.Quality}, 1000))
				return
			}
		}
	default:
		cards, err := e.svc.LoadCards(e.userID, []string{book}, true, nil)
		require.NoError(e.t, err)
		for _, c := range cards {
			if c.Entry == word || c.OriginalEntry == word {
				require.NoError(e.t, e.svc.SaveResult(e.ctx, e.userID, c, grade, 1000))
				return
			}
		}
	}
	e.t.Fatalf("%s of %s is not due for %s", word, book, quizType)
}

// overrideByID sends Mark as correct / incorrect for the attempt id with the
// given learned_at, through handler h and the user of ctx.
func overrideByID(ctx context.Context, h *server.QuizHandler, a answered, learnedAt string, markCorrect bool) (*connect.Response[apiv1.OverrideAnswerResponse], error) {
	return h.OverrideAnswer(ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: a.noteID, SenseId: a.senseID, QuizType: a.quizType, LearnedAt: learnedAt,
		MarkCorrect: &markCorrect, AttemptId: a.attemptID,
	}))
}

// TestOverrideAnswer_ByAttemptID_LivePostgres_Integration pins that Mark as
// correct / incorrect and Undo identify the answer by the attempt id the
// submit returned (issue #123): they rewrite exactly that row whatever date or
// session the request carries, and refuse — with a code, changing nothing —
// an attempt that isn't the caller's, of another quiz type, or not the newest.
// It runs on the example notebooks imported from config.example.yml, through
// the handlers the server uses.
func TestOverrideAnswer_ByAttemptID_LivePostgres_Integration(t *testing.T) {
	env := newOverrideIntervalEnv(t)
	const word, meaning = "pulmonary", "relating to the lungs"
	rev, std := string(notebook.QuizTypeReverse), string(notebook.QuizTypeNotebook)

	for _, qt := range []notebook.QuizType{notebook.QuizTypeNotebook, notebook.QuizTypeReverse} {
		t.Run(string(qt)+"/a wrong date with the right attempt id still overrides the attempt", func(t *testing.T) {
			env.t = t
			env.reset(word)
			a := env.answer(word, meaning, qt, gradeWrong, false)
			row := env.latest(word, string(qt))
			require.Equal(t, row.ID, a.attemptID)
			require.True(t, env.inRelearn(word, qt), "a wrong answer is offered by Relearn")

			wrongDate := plusDays(t, a.learnedAt, -400)
			resp, err := overrideByID(env.ctx, a.handler, a, wrongDate, true)
			require.NoError(t, err)
			got := env.latest(word, string(qt))
			assert.Equal(t, row.ID, got.ID)
			assert.Equal(t, "understood", got.Status)
			assert.Equal(t, 4, got.Quality)
			assert.Equal(t, 7, got.IntervalDays, "a first answer correct with quality 4 is due in 7 days")
			assert.Equal(t, plusDays(t, a.learnedAt, 7), resp.Msg.GetNextReviewDate())
			assert.False(t, env.inRelearn(word, qt), "an answer marked correct is not re-drilled")
		})
	}

	t.Run("a handler that never saw the quiz overrides by attempt id", func(t *testing.T) {
		env.t = t
		const idless, idlessMeaning = "hepatic", "relating to the liver"
		env.reset(idless)
		a := env.answer(idless, idlessMeaning, notebook.QuizTypeReverse, gradeWrong, false)

		cold := server.NewQuizHandler(env.svc)
		cold.SetNoteRepository(env.repos.Note)
		_, err := overrideByID(env.ctx, cold, a, a.learnedAt, true)
		require.NoError(t, err)
		assert.Equal(t, "understood", env.latest(idless, rev).Status)
	})

	t.Run("another user's attempt is not found and nothing changes", func(t *testing.T) {
		env.t = t
		env.reset(word)
		a := env.answer(word, meaning, notebook.QuizTypeReverse, gradeWrong, false)
		before := env.rows(word, rev)

		otherCtx := auth.WithUserID(context.Background(), seedIntegrationUser(t, env.db, "override-attempt-other-"+time.Now().Format("150405.000000")))
		_, err := overrideByID(otherCtx, a.handler, a, a.learnedAt, true)
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Equal(t, "Couldn't mark this answer correct. (Error OVR-109)", rpcMessage(t, err))
		_, err = a.handler.UndoOverrideAnswer(otherCtx, connect.NewRequest(&apiv1.UndoOverrideAnswerRequest{
			NoteId: a.noteID, QuizType: a.quizType, LearnedAt: a.learnedAt, AttemptId: a.attemptID,
			OriginalQuality: 4, OriginalStatus: "understood", OriginalIntervalDays: 30,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Equal(t, "Couldn't undo this change. (Error OVR-109)", rpcMessage(t, err))
		assert.Equal(t, before, env.rows(word, rev))
	})

	t.Run("an attempt of another quiz type is refused and nothing changes", func(t *testing.T) {
		env.t = t
		env.reset(word)
		a := env.answer(word, meaning, notebook.QuizTypeReverse, gradeWrong, false)
		before := env.rows(word, rev)

		a.quizType = apiv1.QuizType_QUIZ_TYPE_STANDARD
		_, err := overrideByID(env.ctx, a.handler, a, a.learnedAt, true)
		require.Error(t, err)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		assert.Equal(t, "Couldn't mark this answer correct. (Error OVR-110)", rpcMessage(t, err))
		assert.Equal(t, before, env.rows(word, rev))
	})

	t.Run("an attempt that isn't the newest is refused and nothing changes", func(t *testing.T) {
		env.t = t
		env.reset(word)
		first := env.answer(word, meaning, notebook.QuizTypeNotebook, gradeWrong, false)
		env.answer(word, meaning, notebook.QuizTypeNotebook, gradeWrong, false)
		before := env.rows(word, std)

		_, err := overrideByID(env.ctx, first.handler, first, first.learnedAt, true)
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Equal(t, "Couldn't mark this answer correct. Only the latest answer to a word can be changed. (Error OVR-103)", rpcMessage(t, err))
		assert.Equal(t, before, env.rows(word, std))
	})

	t.Run("a synonym accepted on retry is overridden by the retry's attempt", func(t *testing.T) {
		env.t = t
		env.reset(word)
		env.grade = gradeSynonym
		h := server.NewQuizHandler(env.svc)
		h.SetNoteRepository(env.repos.Note)
		start, err := h.StartReverseQuiz(env.ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{
			NotebookIds: []string{overrideIntervalBook}, IncludeUnstudied: true,
		}))
		require.NoError(t, err)
		var noteID int64
		for _, c := range start.Msg.GetFlashcards() {
			if c.GetMeaning() == meaning {
				noteID = c.GetNoteId()
			}
		}
		require.NotZero(t, noteID)
		submit := func(accept bool) *apiv1.SubmitReverseAnswerResponse {
			resp, err := h.BatchSubmitReverseAnswers(env.ctx, connect.NewRequest(&apiv1.BatchSubmitReverseAnswersRequest{
				Answers: []*apiv1.SubmitReverseAnswerRequest{{NoteId: noteID, Answer: "a synonym", ResponseTimeMs: 5000, AcceptSynonymAsCorrect: accept}},
			}))
			require.NoError(t, err)
			return resp.Msg.GetResponses()[0]
		}

		first := submit(false)
		assert.Zero(t, first.GetAttemptId(), "a synonym awaiting the retry saves nothing")
		assert.Empty(t, env.rows(word, rev))

		retry := submit(true)
		row := env.latest(word, rev)
		require.Equal(t, row.ID, retry.GetAttemptId())
		require.Equal(t, "understood", row.Status)

		a := answered{noteID: noteID, attemptID: retry.GetAttemptId(), senseID: retry.GetSenseId(), learnedAt: retry.GetLearnedAt(), quizType: apiv1.QuizType_QUIZ_TYPE_REVERSE, handler: h}
		_, err = overrideByID(env.ctx, h, a, a.learnedAt, false)
		require.NoError(t, err)
		got := env.latest(word, rev)
		assert.Equal(t, row.ID, got.ID)
		assert.Equal(t, "misunderstood", got.Status)
		assert.Equal(t, 1, got.Quality)
		assert.True(t, env.inRelearn(word, notebook.QuizTypeReverse), "an answer marked incorrect is re-drilled")
	})
}

// TestOverrideAnswer_StoryWordWithLongSeries_LivePostgres_Integration is the
// shape of the reported failure (issue #123): a story-notebook word whose
// scene form differs from its dictionary form, with a long series of
// Standard, Reverse and freeform answers on earlier days, then a fresh
// Standard answer. Mark as correct on that answer must rewrite it.
func TestOverrideAnswer_StoryWordWithLongSeries_LivePostgres_Integration(t *testing.T) {
	env := newOverrideIntervalEnv(t)
	const book, word = "office-talk", "stepped on my toes"
	std := string(notebook.QuizTypeNotebook)

	var noteID int64
	require.NoError(t, env.db.GetContext(env.ctx, &noteID, `
		SELECT n.id FROM notes n JOIN notebook_notes nn ON nn.note_id = n.id
		WHERE n."usage" = $1 AND n.entry <> n."usage" AND nn.notebook_type = 'story' AND nn.notebook_id = $2`, word, book))
	ageAll := func(days int) {
		_, err := env.db.ExecContext(env.ctx,
			`UPDATE learning_logs SET learned_at = learned_at - make_interval(days => $1) WHERE note_id = $2`, days, noteID)
		require.NoError(t, err)
	}

	env.seedIn(book, word, notebook.QuizTypeNotebook, true) // → 7
	ageAll(8)
	env.seedIn(book, word, notebook.QuizTypeNotebook, true) // → 30
	ageAll(31)
	env.seedIn(book, word, notebook.QuizTypeFreeform, true) // → 90
	env.seedIn(book, word, notebook.QuizTypeReverse, false)
	ageAll(91)

	a := env.answerIn(book, word, "", notebook.QuizTypeNotebook, gradeWrong, false)
	var rows []overrideIntervalRow
	require.NoError(t, env.db.SelectContext(env.ctx, &rows, `
		SELECT id, status, quality, interval_days, learned_at FROM learning_logs
		WHERE note_id = $1 AND quiz_type = $2 ORDER BY learned_at DESC, id DESC`, noteID, std))
	require.Len(t, rows, 3)
	require.Equal(t, rows[0].ID, a.attemptID)
	require.Equal(t, "misunderstood", rows[0].Status)
	require.True(t, env.inRelearn(word, notebook.QuizTypeNotebook) || env.inRelearn("step on someone's toes", notebook.QuizTypeNotebook))

	resp, err := overrideByID(env.ctx, a.handler, a, plusDays(t, a.learnedAt, -1), true)
	require.NoError(t, err)
	var got overrideIntervalRow
	require.NoError(t, env.db.GetContext(env.ctx, &got, `SELECT id, status, quality, interval_days, learned_at FROM learning_logs WHERE id = $1`, a.attemptID))
	assert.Equal(t, "understood", got.Status)
	assert.Equal(t, 4, got.Quality)
	assert.Equal(t, 365, got.IntervalDays, "a correct answer after the freeform answer's 90 days advances to 365")
	assert.Equal(t, plusDays(t, a.learnedAt, 365), resp.Msg.GetNextReviewDate())
	assert.False(t, env.inRelearn(word, notebook.QuizTypeNotebook) || env.inRelearn("step on someone's toes", notebook.QuizTypeNotebook))
}
