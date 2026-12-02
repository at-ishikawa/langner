package clicmd

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/server"
)

// quizNoteIDs starts a quiz of quizType on the example book through h and
// returns each word's note id, keyed by usage — the ids the frontend submits.
func (e *overrideIntervalEnv) quizNoteIDs(h *server.QuizHandler, quizType notebook.QuizType) map[string]int64 {
	e.t.Helper()
	ids := make(map[string]int64)
	if quizType == notebook.QuizTypeReverse {
		start, err := h.StartReverseQuiz(e.ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{
			NotebookIds: []string{overrideIntervalBook}, IncludeUnstudied: true,
		}))
		require.NoError(e.t, err)
		// A reverse card shows the meaning, not the word.
		for _, w := range overrideIntervalWords {
			for _, c := range start.Msg.GetFlashcards() {
				if c.GetMeaning() == w.meaning {
					ids[w.word] = c.GetNoteId()
				}
			}
		}
		return ids
	}
	start, err := h.StartQuiz(e.ctx, connect.NewRequest(&apiv1.StartQuizRequest{
		NotebookIds: []string{overrideIntervalBook}, IncludeUnstudied: true,
	}))
	require.NoError(e.t, err)
	for _, c := range start.Msg.GetFlashcards() {
		ids[c.GetOriginalEntry()] = c.GetNoteId()
		ids[c.GetEntry()] = c.GetNoteId()
	}
	return ids
}

// moveSenseID changes the word's note sense id so that no quiz card carries
// it any more (the card can't be found for the note), until the test ends.
func (e *overrideIntervalEnv) moveSenseID(t *testing.T, word string) {
	_, err := e.db.ExecContext(e.ctx, `UPDATE notes SET sense_id = sense_id || '-moved' WHERE "usage" = $1`, word)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := e.db.ExecContext(e.ctx, `UPDATE notes SET sense_id = left(sense_id, length(sense_id) - 6) WHERE "usage" = $1`, word)
		require.NoError(t, err)
	})
}

// TestBatchSubmit_UnresolvedAnswerIsReported_LivePostgres_Integration pins
// that a batch submit never drops an answer silently (issue #123): an answer
// whose card can't be resolved comes back in place with an error saying why
// and writes nothing, while the rest of the batch is saved. It runs on the
// example notebooks imported from config.example.yml, submitting through a
// fresh handler as a different serverless instance would.
func TestBatchSubmit_UnresolvedAnswerIsReported_LivePostgres_Integration(t *testing.T) {
	env := newOverrideIntervalEnv(t)
	std, rev := string(notebook.QuizTypeNotebook), string(notebook.QuizTypeReverse)

	t.Run("standard: a stale session id is reported, the real note is saved", func(t *testing.T) {
		env.t = t
		env.reset("pulmonary")
		env.reset("hepatic")
		env.grade = gradeWrong
		starter := server.NewQuizHandler(env.svc)
		starter.SetNoteRepository(env.repos.Note)
		ids := env.quizNoteIDs(starter, notebook.QuizTypeNotebook)
		require.Less(t, ids["pulmonary"], int64(1)<<32, "an id-bearing word carries its DB note id")
		require.GreaterOrEqual(t, ids["hepatic"], int64(1)<<32, "an id-less word gets a session id")

		cold := server.NewQuizHandler(env.svc)
		cold.SetNoteRepository(env.repos.Note)
		resp, err := cold.BatchSubmitAnswers(env.ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{
			Answers: []*apiv1.SubmitAnswerRequest{
				{NoteId: ids["hepatic"], Answer: "some answer", ResponseTimeMs: 5000},
				{NoteId: ids["pulmonary"], Answer: "some answer", ResponseTimeMs: 5000},
			},
		}))
		require.NoError(t, err)
		got := resp.Msg.GetResponses()
		require.Len(t, got, 2)

		assert.Equal(t, "This answer wasn't saved. This quiz session has expired — start the quiz again. (Error SAV-201)", got[0].GetError())
		assert.Empty(t, got[0].GetLearnedAt())
		assert.Empty(t, env.rows("hepatic", std), "nothing is written for the unresolved answer")

		assert.Empty(t, got[1].GetError())
		assert.NotEmpty(t, got[1].GetLearnedAt())
		assert.Len(t, env.rows("pulmonary", std), 1, "the resolvable answer is saved")
	})

	for _, qt := range []notebook.QuizType{notebook.QuizTypeNotebook, notebook.QuizTypeReverse} {
		t.Run(string(qt)+": a note whose card can't be found is reported", func(t *testing.T) {
			env.t = t
			env.reset("pulmonary")
			env.grade = gradeWrong
			starter := server.NewQuizHandler(env.svc)
			starter.SetNoteRepository(env.repos.Note)
			noteID := env.quizNoteIDs(starter, qt)["pulmonary"]
			require.NotZero(t, noteID)
			env.moveSenseID(t, "pulmonary")

			cold := server.NewQuizHandler(env.svc)
			cold.SetNoteRepository(env.repos.Note)
			var errMsg, learnedAt string
			if qt == notebook.QuizTypeReverse {
				resp, err := cold.BatchSubmitReverseAnswers(env.ctx, connect.NewRequest(&apiv1.BatchSubmitReverseAnswersRequest{
					Answers: []*apiv1.SubmitReverseAnswerRequest{{NoteId: noteID, Answer: "some answer", ResponseTimeMs: 5000}},
				}))
				require.NoError(t, err)
				require.Len(t, resp.Msg.GetResponses(), 1)
				errMsg, learnedAt = resp.Msg.GetResponses()[0].GetError(), resp.Msg.GetResponses()[0].GetLearnedAt()
			} else {
				resp, err := cold.BatchSubmitAnswers(env.ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{
					Answers: []*apiv1.SubmitAnswerRequest{{NoteId: noteID, Answer: "some answer", ResponseTimeMs: 5000}},
				}))
				require.NoError(t, err)
				require.Len(t, resp.Msg.GetResponses(), 1)
				errMsg, learnedAt = resp.Msg.GetResponses()[0].GetError(), resp.Msg.GetResponses()[0].GetLearnedAt()
			}
			assert.Equal(t, "This answer wasn't saved. (Error SAV-208)", errMsg)
			assert.NotContains(t, errMsg, overrideIntervalBook, "the learner never sees notebook ids")
			assert.Empty(t, learnedAt)
			assert.Empty(t, env.rows("pulmonary", std))
			assert.Empty(t, env.rows("pulmonary", rev))
		})
	}
}
