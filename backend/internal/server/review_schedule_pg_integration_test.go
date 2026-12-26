package server

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/dbseed"
)

// TestUserReviewSchedule_RootsAndSentence_RealConfig_LivePostgres_Integration
// pins that a user's own review schedule (Settings) also schedules the Roots
// quiz (root_family_logs), its Mark as correct, and Word → Sentence — not only
// Word → Meaning / Meaning → Word. config.example.yml, the example notebooks
// imported into Postgres and the server's DB-mode wiring; a user who saved the
// ladder 2, 5, 20, 60 is compared with a user on the server default.
func TestUserReviewSchedule_RootsAndSentence_RealConfig_LivePostgres_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	ladderUser, err := dbseed.SeedUser(t.Context(), f.db, "review-schedule-ladder", "")
	require.NoError(t, err)
	defaultUser, err := dbseed.SeedUser(t.Context(), f.db, "review-schedule-default", "")
	require.NoError(t, err)
	_, err = f.h.UpdateIntervalSettings(userCtx(ladderUser), connect.NewRequest(&apiv1.UpdateIntervalSettingsRequest{
		Settings: &apiv1.IntervalSettings{Algorithm: "fixed", FixedIntervals: []int32{2, 5, 20, 60}},
	}))
	require.NoError(t, err)

	rootInterval := func(t *testing.T, attemptID int64) int {
		t.Helper()
		var days int
		require.NoError(t, f.db.Get(&days, `SELECT interval_days FROM root_family_logs WHERE id = $1`, attemptID))
		return days
	}

	t.Run("a Roots round and its Mark as correct use the user's ladder", func(t *testing.T) {
		got := map[int64][2]int{}
		for _, userID := range []int64{ladderUser, defaultUser} {
			sub := submitPlimtorSkarvus(t, f.h, userID, false)
			plimtor, skarvus := sub.GetFamilies()[0], sub.GetFamilies()[1]
			require.False(t, plimtor.GetCorrect())
			require.True(t, skarvus.GetCorrect())
			got[userID] = [2]int{rootInterval(t, plimtor.GetAttemptId()), rootInterval(t, skarvus.GetAttemptId())}

			if userID == ladderUser {
				assert.Equal(t, [2]int{2, 5}, got[userID], "wrong → the ladder's first step; right → one step up")
				_, err := f.h.OverrideRootFamilyMeaning(userCtx(userID), connect.NewRequest(&apiv1.OverrideRootFamilyMeaningRequest{
					AttemptId: plimtor.GetAttemptId(), MarkCorrect: true,
				}))
				require.NoError(t, err)
				assert.Equal(t, 5, rootInterval(t, plimtor.GetAttemptId()), "marked correct → rescheduled on the ladder")
			}
		}
		assert.NotEqual(t, got[ladderUser], got[defaultUser], "the default user is not on the ladder")
	})

	t.Run("a Word → Sentence answer uses the user's ladder", func(t *testing.T) {
		ids := []string{sentenceNotebook}
		got := map[int64]int{}
		for _, userID := range []int64{ladderUser, defaultUser} {
			ctx := userCtx(userID)
			std, err := f.h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: ids, IncludeUnstudied: true}))
			require.NoError(t, err)
			var answers []*apiv1.SubmitAnswerRequest
			for _, c := range std.Msg.GetFlashcards() {
				answers = append(answers, &apiv1.SubmitAnswerRequest{NoteId: c.GetNoteId(), Answer: "a meaning", ResponseTimeMs: 1000, NotebookName: c.GetNotebookName()})
			}
			_, err = f.h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{Answers: answers}))
			require.NoError(t, err)

			start, err := f.h.StartSentenceQuiz(ctx, connect.NewRequest(&apiv1.StartSentenceQuizRequest{
				NotebookIds: ids, ExcludeStandardDue: true, ExcludeReverseDue: true,
			}))
			require.NoError(t, err)
			var card *apiv1.SentenceCard
			for _, c := range start.Msg.GetCards() {
				if c.GetEntry() == "sleep on it" {
					card = c
				}
			}
			require.NotNil(t, card)
			res, err := f.h.BatchSubmitSentenceAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitSentenceAnswersRequest{Answers: []*apiv1.SubmitSentenceAnswerRequest{{
				NoteId: card.GetNoteId(), Sentence: "We decided to sleep on it before signing.", ResponseTimeMs: 20000, NotebookName: card.GetNotebookName(),
			}}}))
			require.NoError(t, err)
			r := res.Msg.GetResponses()[0]
			require.True(t, r.GetCorrect())
			var days int
			require.NoError(t, f.db.Get(&days, `SELECT interval_days FROM learning_logs WHERE id = $1`, r.GetAttemptId()))
			got[userID] = days
		}
		assert.Equal(t, 5, got[ladderUser], "a first right sentence → one step up the user's ladder")
		assert.NotEqual(t, got[ladderUser], got[defaultUser], "the default user is not on the ladder")
	})
}
