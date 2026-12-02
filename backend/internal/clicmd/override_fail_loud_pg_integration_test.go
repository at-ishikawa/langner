package clicmd

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/server"
)

// rpcMessage is the message of a Connect error — what the frontend shows.
func rpcMessage(t *testing.T, err error) string {
	t.Helper()
	var ce *connect.Error
	require.ErrorAs(t, err, &ce)
	return ce.Message()
}

// inRelearnPool reports whether the word is offered by Relearn as a reverse
// card, read the way StartRelearnQuiz reads it.
func (e *overrideIntervalEnv) inRelearnPool(word string) bool {
	cards, err := e.svc.LoadRelearnPool(e.userID, time.Now().AddDate(0, 0, -7))
	require.NoError(e.t, err)
	for _, c := range cards {
		rc := c.ReverseCard()
		if c.Format == notebook.QuizTypeReverse && (rc.Expression == word || rc.AltForm == word) {
			return true
		}
	}
	return false
}

// TestOverrideAnswer_FailsLoudly_LivePostgres_Integration pins that Mark as
// correct / Undo either save or return an error the UI shows — never a
// success that wrote nothing (issue #123). It runs on the example notebooks
// imported from config.example.yml, through the same handler the server uses.
func TestOverrideAnswer_FailsLoudly_LivePostgres_Integration(t *testing.T) {
	env := newOverrideIntervalEnv(t)
	const word, meaning = "pulmonary", "relating to the lungs"
	qt := string(notebook.QuizTypeReverse)
	markCorrect := true

	t.Run("mark as correct saves and drops the word from Relearn", func(t *testing.T) {
		env.t = t
		env.reset(word)
		a := env.answer(word, meaning, notebook.QuizTypeReverse, gradeWrong, false)
		require.Equal(t, "misunderstood", env.latest(word, qt).Status)
		require.True(t, env.inRelearnPool(word), "a wrong answer is offered by Relearn")

		resp := env.override(a, true)
		got := env.latest(word, qt)
		assert.Equal(t, "understood", got.Status)
		assert.Equal(t, 4, got.Quality)
		assert.NotEmpty(t, resp.GetNextReviewDate())
		assert.False(t, env.inRelearnPool(word), "an answer marked correct is not re-drilled")
	})

	// Without an attempt id (a server keeping learning history in YAML, or an
	// old client) the attempt is found by word and date.
	t.Run("without an attempt id, an attempt that isn't there is not found and nothing changes", func(t *testing.T) {
		env.t = t
		env.reset(word)
		a := env.answer(word, meaning, notebook.QuizTypeReverse, gradeWrong, false)
		before := env.rows(word, qt)

		var logs bytes.Buffer
		prevLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(prevLogger)

		wrongDate := plusDays(t, a.learnedAt, -3)
		_, err := a.handler.OverrideAnswer(env.ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
			NoteId: a.noteID, SenseId: a.senseID, QuizType: a.quizType, LearnedAt: wrongDate, MarkCorrect: &markCorrect,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		msg := rpcMessage(t, err)
		assert.Equal(t, "Couldn't mark this answer correct. (Error OVR-102)", msg, "the learner sees a plain message and the code")
		assert.NotContains(t, msg, wrongDate, "…never attempt dates")
		assert.NotContains(t, msg, overrideIntervalBook, "…or notebook ids")
		// The server log carries the same code with the detail that finds the cause.
		assert.Contains(t, logs.String(), "code=OVR-102")
		assert.Contains(t, logs.String(), "has no reverse attempt dated "+wrongDate, "the log says which attempt was missing")
		assert.Contains(t, logs.String(), "newest reverse attempts are dated: "+a.learnedAt, "…and which attempts exist")
		assert.Contains(t, logs.String(), "sense_id="+a.senseID)
		assert.Equal(t, before, env.rows(word, qt), "the wrong-date override must not touch any row")

		// The attempt deleted between the answer and the click.
		env.reset(word)
		_, err = a.handler.OverrideAnswer(env.ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
			NoteId: a.noteID, SenseId: a.senseID, QuizType: a.quizType, LearnedAt: a.learnedAt, MarkCorrect: &markCorrect,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Empty(t, env.rows(word, qt))
	})

	t.Run("without an attempt id, an id-less card on a fresh handler is an error, not a success", func(t *testing.T) {
		env.t = t
		const idless, idlessMeaning = "hepatic", "relating to the liver"
		env.reset(idless)
		a := env.answer(idless, idlessMeaning, notebook.QuizTypeReverse, gradeWrong, false)
		require.GreaterOrEqual(t, a.noteID, int64(1)<<32, "an id-less card gets a session id")
		before := env.rows(idless, qt)

		cold := server.NewQuizHandler(env.svc)
		cold.SetNoteRepository(env.repos.Note)
		_, err := cold.OverrideAnswer(env.ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
			NoteId: a.noteID, SenseId: a.senseID, QuizType: a.quizType, LearnedAt: a.learnedAt, MarkCorrect: &markCorrect,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Equal(t, "Couldn't mark this answer correct. This quiz session has expired — start the quiz again. (Error ACT-103)", rpcMessage(t, err))
		assert.Equal(t, before, env.rows(idless, qt), "nothing is written")
		assert.Equal(t, "misunderstood", env.latest(idless, qt).Status)
	})

	t.Run("undo of an attempt that isn't there is not found", func(t *testing.T) {
		env.t = t
		env.reset(word)
		a := env.answer(word, meaning, notebook.QuizTypeReverse, gradeWrong, false)
		resp := env.override(a, true)
		env.reset(word)

		_, err := a.handler.UndoOverrideAnswer(env.ctx, connect.NewRequest(&apiv1.UndoOverrideAnswerRequest{
			NoteId: a.noteID, SenseId: a.senseID, QuizType: a.quizType, LearnedAt: a.learnedAt, AttemptId: a.attemptID,
			OriginalQuality: resp.GetOriginalQuality(), OriginalStatus: resp.GetOriginalStatus(), OriginalIntervalDays: resp.GetOriginalIntervalDays(),
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Equal(t, "Couldn't undo this change. (Error OVR-109)", rpcMessage(t, err))
	})
}

// TestOverrideAnswer_Grammar_LivePostgres_Integration pins that Mark as
// correct on a grammar blank rewrites the blank's attempt. Grammar attempts
// are keyed by their correction (grammar_corrections), not a note, and the
// override used to look the target up among notes — a silent no-op that the
// fail-loud change turned into NotFound.
func TestOverrideAnswer_Grammar_LivePostgres_Integration(t *testing.T) {
	env := newOverrideIntervalEnv(t)
	h := server.NewQuizHandler(env.svc)
	h.SetNoteRepository(env.repos.Note)

	start, err := h.StartGrammarQuiz(env.ctx, connect.NewRequest(&apiv1.StartGrammarQuizRequest{
		NotebookIds: []string{"journal"}, IncludeUnstudied: true,
	}))
	require.NoError(t, err)
	require.NotEmpty(t, start.Msg.GetPosts())
	blank := start.Msg.GetPosts()[0].GetBlanks()[0]

	// A skipped blank is graded wrong without the LLM.
	resp, err := h.SubmitGrammarPost(env.ctx, connect.NewRequest(&apiv1.SubmitGrammarPostRequest{
		Answers: []*apiv1.GrammarBlankAnswer{{NoteId: blank.GetNoteId(), IsSkipped: true}},
	}))
	require.NoError(t, err)
	r := resp.Msg.GetResults()[0]
	require.False(t, r.GetCorrect())
	require.NotEmpty(t, r.GetLearnedAt())

	status := func() (string, int) {
		var row struct {
			ID      int64  `db:"id"`
			Status  string `db:"status"`
			Quality int    `db:"quality"`
		}
		require.NoError(t, env.db.GetContext(env.ctx, &row, `
			SELECT l.id, l.status, l.quality FROM learning_logs l
			JOIN grammar_corrections c ON c.id = l.correction_id
			WHERE c.sense_id = $1 AND l.user_id = $2 ORDER BY l.learned_at DESC, l.id DESC LIMIT 1`,
			blank.GetSenseId(), env.userID))
		require.Equal(t, r.GetAttemptId(), row.ID, "the submit returns the saved row's id")
		return row.Status, row.Quality
	}
	s, q := status()
	require.Equal(t, "misunderstood", s)
	require.Equal(t, 1, q)

	markCorrect := true
	ov, err := h.OverrideAnswer(env.ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: blank.GetNoteId(), SenseId: r.GetSenseId(), QuizType: apiv1.QuizType_QUIZ_TYPE_GRAMMAR,
		LearnedAt: r.GetLearnedAt(), MarkCorrect: &markCorrect, AttemptId: r.GetAttemptId(),
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, ov.Msg.GetNextReviewDate())
	s, q = status()
	assert.Equal(t, "understood", s)
	assert.Equal(t, 4, q)

	_, err = h.UndoOverrideAnswer(env.ctx, connect.NewRequest(&apiv1.UndoOverrideAnswerRequest{
		NoteId: blank.GetNoteId(), SenseId: r.GetSenseId(), QuizType: apiv1.QuizType_QUIZ_TYPE_GRAMMAR, LearnedAt: r.GetLearnedAt(),
		AttemptId: r.GetAttemptId(), OriginalQuality: ov.Msg.GetOriginalQuality(), OriginalStatus: ov.Msg.GetOriginalStatus(), OriginalIntervalDays: ov.Msg.GetOriginalIntervalDays(),
	}))
	require.NoError(t, err)
	s, q = status()
	assert.Equal(t, "misunderstood", s)
	assert.Equal(t, 1, q)
}
