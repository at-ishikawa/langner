package server

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// TestNotebookWordsWithRoots_RealConfig_PG_Integration drives a Notebook words
// session with all three parts — Standard, Reverse and Roots — the way the web
// app runs it against langner-server in DB mode: config.example.yml, the
// example notebooks imported into Postgres (root-families-demo: a definitions
// notebook and the etymology notebook it pairs with by id), and the handlers.
// The start screen's selection is one section ("UNIT ONE") of one notebook,
// sent to every part as the same notebook_sections.
//
// It asserts that the root families' section counts line up with the
// notebook's sections by title and equal the families the Roots part asks,
// and that each part's answers land in its own store only: Standard and
// Reverse in learning_logs under their own quiz type, Roots in
// root_family_logs — none in another's.
func TestNotebookWordsWithRoots_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "notebook-words-roots", "")
	require.NoError(t, err)
	ctx := userCtx(userID)
	const unit = "UNIT ONE"
	sections := []*apiv1.NotebookSection{{NotebookId: rootFamilyNotebook, SectionTitles: []string{unit}}}

	startStandard := func() []*apiv1.Flashcard {
		res, err := f.h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookSections: sections, IncludeUnstudied: true}))
		require.NoError(t, err)
		return res.Msg.GetFlashcards()
	}

	// Seed: one word of the unit answered in Standard earlier, so it is due
	// only in Reverse and the session has a Reverse card.
	seedCards := startStandard()
	require.NotEmpty(t, seedCards)
	_, err = f.h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{Answers: []*apiv1.SubmitAnswerRequest{{
		NoteId: seedCards[0].GetNoteId(), Answer: "a meaning", ResponseTimeMs: 1000, NotebookName: rootFamilyNotebook,
	}}}))
	require.NoError(t, err)
	seededLogs := f.count(t, `SELECT count(*) FROM learning_logs WHERE user_id = $1`, userID)
	require.Equal(t, 1, seededLogs)

	// The start screen: the definitions notebook's sections and the root
	// families' sections share titles, so the picker shows both counts on one
	// row.
	quizOpts, err := f.h.GetQuizOptions(ctx, connect.NewRequest(&apiv1.GetQuizOptionsRequest{IncludeUnstudied: true}))
	require.NoError(t, err)
	var wordSection *apiv1.NotebookSectionSummary
	for _, n := range quizOpts.Msg.GetNotebooks() {
		if n.GetNotebookId() == rootFamilyNotebook && n.GetKind() != "Etymology" {
			for _, s := range n.GetSections() {
				if s.GetTitle() == unit {
					wordSection = s
				}
			}
		}
	}
	require.NotNil(t, wordSection, "the definitions notebook lists %s", unit)
	rootOpts, err := f.h.GetRootFamilyOptions(ctx, connect.NewRequest(&apiv1.GetRootFamilyOptionsRequest{}))
	require.NoError(t, err)
	var rootSection *apiv1.RootFamilySection
	for _, n := range rootOpts.Msg.GetNotebooks() {
		if n.GetNotebookId() == rootFamilyNotebook {
			for _, s := range n.GetSections() {
				if s.GetTitle() == unit {
					rootSection = s
				}
			}
		}
	}
	require.NotNil(t, rootSection, "the root families of %s are counted under the same title", unit)
	assert.Equal(t, int32(2), rootSection.GetDueFamilyCount(), "glorbare and vexanare")

	// The session: the three starts the hub sends.
	standard := startStandard()
	revRes, err := f.h.StartReverseQuiz(ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{
		NotebookSections: sections, IncludeUnstudied: true, ExcludeStandardDue: true,
	}))
	require.NoError(t, err)
	reverse := revRes.Msg.GetFlashcards()
	rootRes, err := f.h.StartRootFamilyQuiz(ctx, connect.NewRequest(&apiv1.StartRootFamilyQuizRequest{
		NotebookIds: []string{rootFamilyNotebook}, NotebookSections: sections,
	}))
	require.NoError(t, err)
	rounds := rootRes.Msg.GetRounds()

	require.NotEmpty(t, standard)
	require.Len(t, reverse, 1, "the word answered in Standard earlier is due only in Reverse")
	assert.Equal(t, wordSection.GetCombinedReviewCount(), int32(len(standard)+len(reverse)),
		"the word count is what the Standard and Reverse parts ask")
	asked := make(map[string]bool)
	for _, r := range rounds {
		for _, k := range r.GetFamilies() {
			asked[k.GetOrigin()] = true
		}
	}
	assert.Equal(t, map[string]bool{"glorbare": true, "vexanare": true}, asked,
		"the Roots part asks exactly the unit's due families")
	assert.Equal(t, int(rootSection.GetDueFamilyCount()), len(asked))

	// Standard and Reverse answers: learning_logs, each under its own quiz type.
	var stdAnswers []*apiv1.SubmitAnswerRequest
	for _, c := range standard {
		stdAnswers = append(stdAnswers, &apiv1.SubmitAnswerRequest{NoteId: c.GetNoteId(), Answer: "a meaning", ResponseTimeMs: 1000, NotebookName: c.GetNotebookName()})
	}
	stdRes, err := f.h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{Answers: stdAnswers}))
	require.NoError(t, err)
	revSubmit, err := f.h.BatchSubmitReverseAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitReverseAnswersRequest{
		Answers: []*apiv1.SubmitReverseAnswerRequest{{NoteId: reverse[0].GetNoteId(), Answer: "a word", ResponseTimeMs: 1000, NotebookName: rootFamilyNotebook}},
	}))
	require.NoError(t, err)
	attemptType := func(id int64) string {
		var qt string
		require.NoError(t, f.db.Get(&qt, `SELECT quiz_type FROM learning_logs WHERE id = $1 AND user_id = $2`, id, userID))
		return qt
	}
	for _, r := range stdRes.Msg.GetResponses() {
		require.Empty(t, r.GetError())
		assert.Equal(t, string(notebook.QuizTypeNotebook), attemptType(r.GetAttemptId()))
	}
	rr := revSubmit.Msg.GetResponses()[0]
	require.Empty(t, rr.GetError())
	assert.Equal(t, string(notebook.QuizTypeReverse), attemptType(rr.GetAttemptId()))
	assert.Zero(t, f.count(t, `SELECT count(*) FROM root_family_logs WHERE user_id = $1`, userID),
		"word answers write no root family log")
	wordState := f.wordStateFingerprint(t)

	// Roots rounds: root_family_logs only, one per family of the unit.
	for _, round := range rounds {
		res, err := f.h.SubmitRootFamilyRound(ctx, connect.NewRequest(answer(t, round, false)))
		require.NoError(t, err)
		for _, fam := range res.Msg.GetFamilies() {
			assert.True(t, fam.GetCorrect(), "family %s", fam.GetOrigin())
			assert.NotZero(t, fam.GetAttemptId())
		}
	}
	assert.Equal(t, 2, f.count(t, `SELECT count(*) FROM root_family_logs WHERE user_id = $1`, userID))
	assert.Equal(t, 2, f.count(t, `SELECT count(*) FROM root_family_logs WHERE user_id = $1 AND origin IN ('glorbare', 'vexanare')`, userID))
	assert.Equal(t, wordState, f.wordStateFingerprint(t), "Roots rounds write no word-level learning record")
	assert.Equal(t, seededLogs+len(standard)+len(reverse), f.count(t, `SELECT count(*) FROM learning_logs WHERE user_id = $1`, userID))
	assert.Zero(t, f.count(t, `SELECT count(*) FROM learning_logs WHERE user_id = $1 AND quiz_type NOT IN ('notebook', 'reverse')`, userID))
}

// TestRootFamilyCompanion_RealConfig_PG_Integration pins the Roots count: a
// family that isn't due may join a round as a companion so there is
// something to sort against, but only the due families are graded as results
// and saved. The start screen's count is exactly the rows a session writes,
// and the companion's schedule doesn't move. The state is made through the
// real write path: a first session in which plimtor is named wrong and every
// other family right.
func TestRootFamilyCompanion_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "root-family-companion", "")
	require.NoError(t, err)
	ctx := userCtx(userID)

	first := f.start(t, f.h, userID)
	for _, round := range first {
		req := answer(t, round, false)
		for i, k := range req.GetFamilies() {
			if k.GetOrigin() == "plimtor" {
				req.Groups[i].Meaning = "wrong on purpose"
			}
		}
		_, err := f.h.SubmitRootFamilyRound(ctx, connect.NewRequest(req))
		require.NoError(t, err)
	}
	require.Equal(t, 4, f.count(t, `SELECT count(*) FROM root_family_logs WHERE user_id = $1`, userID),
		"a fresh session counts and saves all four families once")
	require.Equal(t, 1, f.dueCount(t, f.h, userID), "only plimtor, named wrong, is due")

	type logRow struct {
		ID           int64  `db:"id"`
		Status       string `db:"status"`
		IntervalDays int    `db:"interval_days"`
		LearnedAt    string `db:"learned_at"`
	}
	schedule := func(origin string) []logRow {
		var rows []logRow
		require.NoError(t, f.db.Select(&rows, `SELECT id, status, interval_days, learned_at::text AS learned_at
			FROM root_family_logs WHERE user_id = $1 AND origin = $2 ORDER BY id`, userID, origin))
		return rows
	}
	before := f.count(t, `SELECT count(*) FROM root_family_logs WHERE user_id = $1`, userID)

	rounds := f.start(t, f.h, userID)
	require.Len(t, rounds, 1)
	round := rounds[0]
	require.Len(t, round.GetTargets(), 1)
	require.Equal(t, "plimtor", round.GetTargets()[0].GetOrigin())
	require.Len(t, round.GetFamilies(), 2, "plimtor is sorted against a companion")
	companion := round.GetFamilies()[1].GetOrigin()
	if companion == "plimtor" {
		companion = round.GetFamilies()[0].GetOrigin()
	}
	companionBefore := schedule(companion)
	require.NotEmpty(t, companionBefore)

	res, err := f.h.SubmitRootFamilyRound(ctx, connect.NewRequest(answer(t, round, false)))
	require.NoError(t, err)
	for _, fam := range res.Msg.GetFamilies() {
		counted := fam.GetOrigin() == "plimtor"
		assert.Equal(t, counted, fam.GetCounted(), fam.GetOrigin())
		assert.Equal(t, counted, fam.GetAttemptId() != 0, fam.GetOrigin())
		assert.True(t, fam.GetCorrect(), "the companion is still graded for the feedback")
	}

	written := f.count(t, `SELECT count(*) FROM root_family_logs WHERE user_id = $1`, userID) - before
	assert.Equal(t, 1, written, "a row only for the due family, as many as the start screen counted")
	assert.Equal(t, companionBefore, schedule(companion), "the companion's schedule is unchanged")
	assert.Equal(t, 0, f.dueCount(t, f.h, userID))
}
