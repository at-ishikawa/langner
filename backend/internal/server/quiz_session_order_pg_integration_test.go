package server

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/dbseed"
)

// dailyReviewNotebook is examples/flashcards/daily-review: 80 idioms in four
// weekly decks.
const dailyReviewNotebook = "daily-review"

// sessionOrderMisses are the daily-review words answered wrong "yesterday".
var sessionOrderMisses = map[string]bool{
	"spill the beans": true, "time flies": true, "out of the blue": true,
	"on cloud nine": true, "know the ropes": true,
}

// TestSessionOrder_MissedFirst_RealConfig_PG_Integration drives the three word
// quizzes the way langner-server runs them in DB mode — config.example.yml, the
// example notebooks imported into Postgres, the DB state repositories, the
// Connect handlers, shuffling on — under both interval algorithms. Every
// daily-review word is answered through the real batch submit handlers (the
// misses right, then wrong). Between and after the two rounds,
// learning_logs.learned_at is moved back with SQL: every right answer is its
// interval plus 0–9 days old, so the word is due today, and each wrong answer
// was given yesterday.
// Each start handler then puts the five misses first, in every one of many
// loads.
func TestSessionOrder_MissedFirst_RealConfig_PG_Integration(t *testing.T) {
	for _, algorithm := range []string{"modified_sm2", "fixed"} {
		t.Run(algorithm, func(t *testing.T) {
			f := setupRootFamilyFixture(t)
			f.cfg.Quiz.Algorithm = algorithm
			require.False(t, f.cfg.Quiz.DisableShuffle, "config.example.yml shuffles, like production")
			f.svc, f.h = f.newHandler()
			userID, err := dbseed.SeedUser(t.Context(), f.db, "session-order", "")
			require.NoError(t, err)
			ctx := userCtx(userID)
			ids := []string{dailyReviewNotebook}

			// Word → Meaning: every word right, the misses then wrong.
			std, err := f.h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: ids, IncludeUnstudied: true}))
			require.NoError(t, err)
			require.Len(t, std.Msg.GetFlashcards(), 80)
			entryOf := make(map[int64]string)
			var right, wrong []*apiv1.SubmitAnswerRequest
			for _, c := range std.Msg.GetFlashcards() {
				entryOf[c.GetNoteId()] = c.GetEntry()
				right = append(right, &apiv1.SubmitAnswerRequest{NoteId: c.GetNoteId(), Answer: "a meaning", ResponseTimeMs: 1000, NotebookName: c.GetNotebookName()})
				if sessionOrderMisses[c.GetEntry()] {
					wrong = append(wrong, &apiv1.SubmitAnswerRequest{NoteId: c.GetNoteId(), Answer: "wrong meaning", ResponseTimeMs: 1000, NotebookName: c.GetNotebookName()})
				}
			}
			submitStandard(t, f, ctx, right, true)
			ageRightAnswers(t, f, userID, "notebook")
			submitStandard(t, f, ctx, wrong, false)
			ageMisses(t, f, userID, "notebook")

			// Meaning → Word: the same.
			rev, err := f.h.StartReverseQuiz(ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{NotebookIds: ids, IncludeUnstudied: true}))
			require.NoError(t, err)
			require.Len(t, rev.Msg.GetFlashcards(), 80)
			var revRight, revWrong []*apiv1.SubmitReverseAnswerRequest
			for _, c := range rev.Msg.GetFlashcards() {
				entry := entryOf[c.GetNoteId()]
				require.NotEmpty(t, entry, "a reverse card has the note id of its Word → Meaning card")
				revRight = append(revRight, &apiv1.SubmitReverseAnswerRequest{NoteId: c.GetNoteId(), Answer: entry, ResponseTimeMs: 1000, NotebookName: c.GetNotebookName()})
				if sessionOrderMisses[entry] {
					revWrong = append(revWrong, &apiv1.SubmitReverseAnswerRequest{NoteId: c.GetNoteId(), Answer: "wrong", ResponseTimeMs: 1000, NotebookName: c.GetNotebookName()})
				}
			}
			submitReverse(t, f, ctx, revRight, true)
			ageRightAnswers(t, f, userID, "reverse")
			submitReverse(t, f, ctx, revWrong, false)
			ageMisses(t, f, userID, "reverse")

			// Word → Sentence (every word has a correct Word → Meaning answer).
			sen, err := f.h.StartSentenceQuiz(ctx, connect.NewRequest(&apiv1.StartSentenceQuizRequest{NotebookIds: ids}))
			require.NoError(t, err)
			require.Len(t, sen.Msg.GetCards(), 80)
			var senRight, senWrong []*apiv1.SubmitSentenceAnswerRequest
			for _, c := range sen.Msg.GetCards() {
				senRight = append(senRight, &apiv1.SubmitSentenceAnswerRequest{
					NoteId: c.GetNoteId(), Sentence: "Last week my friend and I had to " + c.GetEntry() + " again.", ResponseTimeMs: 20000, NotebookName: c.GetNotebookName(),
				})
				if sessionOrderMisses[c.GetEntry()] {
					senWrong = append(senWrong, &apiv1.SubmitSentenceAnswerRequest{NoteId: c.GetNoteId(), IsSkipped: true, ResponseTimeMs: 20000, NotebookName: c.GetNotebookName()})
				}
			}
			submitSentence(t, f, ctx, senRight, true)
			ageRightAnswers(t, f, userID, "sentence")
			submitSentence(t, f, ctx, senWrong, false)
			ageMisses(t, f, userID, "sentence")

			require.Equal(t, len(sessionOrderMisses), f.count(t, `
				SELECT count(*) FROM learning_logs l WHERE user_id = $1 AND quiz_type = 'notebook' AND status = 'misunderstood'
				AND learned_at = (SELECT max(learned_at) FROM learning_logs m WHERE m.note_id = l.note_id AND m.quiz_type = 'notebook' AND m.user_id = $1)`, userID))

			loads := map[string]func(t *testing.T) []string{
				"Word → Meaning": func(t *testing.T) []string {
					res, err := f.h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: ids}))
					require.NoError(t, err)
					var out []string
					for _, c := range res.Msg.GetFlashcards() {
						out = append(out, c.GetEntry())
					}
					return out
				},
				"Meaning → Word": func(t *testing.T) []string {
					res, err := f.h.StartReverseQuiz(ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{NotebookIds: ids}))
					require.NoError(t, err)
					var out []string
					for _, c := range res.Msg.GetFlashcards() {
						out = append(out, entryOf[c.GetNoteId()])
					}
					return out
				},
				"Word → Sentence": func(t *testing.T) []string {
					res, err := f.h.StartSentenceQuiz(ctx, connect.NewRequest(&apiv1.StartSentenceQuizRequest{NotebookIds: ids}))
					require.NoError(t, err)
					var out []string
					for _, c := range res.Msg.GetCards() {
						out = append(out, c.GetEntry())
					}
					return out
				},
			}
			for name, load := range loads {
				t.Run(name, func(t *testing.T) {
					firsts := make(map[string]bool)
					for run := 0; run < 20; run++ {
						entries := load(t)
						require.Len(t, entries, 80, "every word is due")
						got := make(map[string]bool)
						for _, e := range entries[:len(sessionOrderMisses)] {
							got[e] = true
						}
						require.Equal(t, sessionOrderMisses, got, "run %d: the misses come first, got %v", run, entries[:len(sessionOrderMisses)])
						firsts[entries[0]] = true
					}
					assert.Greater(t, len(firsts), 1, "the misses are shuffled among themselves")
				})
			}
		})
	}
}

func submitStandard(t *testing.T, f rootFamilyFixture, ctx context.Context, answers []*apiv1.SubmitAnswerRequest, wantCorrect bool) {
	t.Helper()
	res, err := f.h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{Answers: answers}))
	require.NoError(t, err)
	require.Len(t, res.Msg.GetResponses(), len(answers))
	for _, r := range res.Msg.GetResponses() {
		require.Empty(t, r.GetError())
		require.Equal(t, wantCorrect, r.GetCorrect())
	}
}

func submitReverse(t *testing.T, f rootFamilyFixture, ctx context.Context, answers []*apiv1.SubmitReverseAnswerRequest, wantCorrect bool) {
	t.Helper()
	res, err := f.h.BatchSubmitReverseAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitReverseAnswersRequest{Answers: answers}))
	require.NoError(t, err)
	require.Len(t, res.Msg.GetResponses(), len(answers))
	for _, r := range res.Msg.GetResponses() {
		require.Empty(t, r.GetError())
		require.Equal(t, wantCorrect, r.GetCorrect())
	}
}

func submitSentence(t *testing.T, f rootFamilyFixture, ctx context.Context, answers []*apiv1.SubmitSentenceAnswerRequest, wantCorrect bool) {
	t.Helper()
	res, err := f.h.BatchSubmitSentenceAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitSentenceAnswersRequest{Answers: answers}))
	require.NoError(t, err)
	require.Len(t, res.Msg.GetResponses(), len(answers))
	for _, r := range res.Msg.GetResponses() {
		require.Empty(t, r.GetError())
		require.Equal(t, wantCorrect, r.GetCorrect(), "%s: %s", r.GetEntry(), r.GetReason())
	}
}

// ageRightAnswers moves every quizType answer of the user back by its interval
// plus 0–9 days, so each word is due today, 0–9 days late.
func ageRightAnswers(t *testing.T, f rootFamilyFixture, userID int64, quizType string) {
	t.Helper()
	_, err := f.db.Exec(`UPDATE learning_logs
		SET learned_at = learned_at - make_interval(days => COALESCE(interval_days, 0) + (id % 10)::int) - interval '1 hour'
		WHERE user_id = $1 AND quiz_type = $2`, userID, quizType)
	require.NoError(t, err)
}

// ageMisses moves every wrong quizType answer of the user back to yesterday.
func ageMisses(t *testing.T, f rootFamilyFixture, userID int64, quizType string) {
	t.Helper()
	_, err := f.db.Exec(`UPDATE learning_logs SET learned_at = learned_at - interval '25 hours'
		WHERE user_id = $1 AND quiz_type = $2 AND status = 'misunderstood'`, userID, quizType)
	require.NoError(t, err)
}
