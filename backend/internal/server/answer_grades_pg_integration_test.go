package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/clicmd"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// jsonList scans a TEXT[] column read with to_json.
type jsonList []string

func (l *jsonList) Scan(src any) error {
	b, ok := src.([]byte)
	if !ok {
		s, _ := src.(string)
		b = []byte(s)
	}
	return json.Unmarshal(b, (*[]string)(l))
}

// answerGradeRow is one answer_grades row as the test reads it.
type answerGradeRow struct {
	ID                   int64         `db:"id"`
	QuizType             string        `db:"quiz_type"`
	NotebookID           string        `db:"notebook_id"`
	Expression           string        `db:"expression"`
	OriginLanguage       string        `db:"origin_language"`
	ReferenceMeaning     string        `db:"reference_meaning"`
	AcceptedForms        jsonList      `db:"accepted_forms"`
	Contexts             jsonList      `db:"contexts"`
	Answer               string        `db:"answer"`
	FirstAnswer          string        `db:"first_answer"`
	GradedBy             string        `db:"graded_by"`
	GraderCorrect        bool          `db:"grader_correct"`
	GraderClassification string        `db:"grader_classification"`
	GraderReason         string        `db:"grader_reason"`
	Provider             string        `db:"provider"`
	Model                string        `db:"model"`
	PromptVersion        string        `db:"prompt_version"`
	GradedCorrect        bool          `db:"graded_correct"`
	FinalCorrect         bool          `db:"final_correct"`
	OverriddenAt         sql.NullTime  `db:"overridden_at"`
	LearningLogID        sql.NullInt64 `db:"learning_log_id"`
	RootFamilyLogID      sql.NullInt64 `db:"root_family_log_id"`
}

// TestAnswerGrades_RealConfig_PG_Integration records graded answers the way
// langner-server runs in DB mode — config.example.yml, the example notebooks
// imported into Postgres, bootstrap's DB repositories and the Connect
// handlers, graded by the deterministic mock grader: every normal quiz type
// writes one row per saved attempt (model verdicts and deterministic ones
// told apart), Mark as correct / incorrect and Undo update the attempt's row,
// Relearn records nothing, and `langner-admin eval export` writes the rows as
// a case file whose expected verdicts are the final verdicts.
func TestAnswerGrades_RealConfig_PG_Integration(t *testing.T) {
	f := setupRootFamilyFixture(t)
	userID, err := dbseed.SeedUser(context.Background(), f.db, "answer-grades", "")
	require.NoError(t, err)
	other, err := dbseed.SeedUser(context.Background(), f.db, "answer-grades-other", "")
	require.NoError(t, err)
	ctx := userCtx(userID)
	ids := []string{sentenceNotebook}

	rows := func(t *testing.T, quizType string) map[string]answerGradeRow {
		t.Helper()
		var list []answerGradeRow
		require.NoError(t, f.db.Select(&list, `SELECT id, quiz_type, notebook_id, expression, origin_language, reference_meaning,
			to_json(accepted_forms) AS accepted_forms, to_json(contexts) AS contexts, answer, first_answer, graded_by, grader_correct, grader_classification, grader_reason,
			provider, model, prompt_version, graded_correct, final_correct, overridden_at, learning_log_id, root_family_log_id
			FROM answer_grades WHERE user_id = $1 AND quiz_type = $2 ORDER BY id`, userID, quizType))
		out := make(map[string]answerGradeRow, len(list))
		for _, r := range list {
			require.NotContains(t, out, r.Expression, "one row per attempt")
			out[r.Expression] = r
		}
		return out
	}
	gradeCount := func(t *testing.T) int {
		return f.count(t, `SELECT count(*) FROM answer_grades`)
	}

	// Word → Meaning: a model verdict each way, "Don't know" and an empty answer.
	stdStart, err := f.h.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{NotebookIds: ids, IncludeUnstudied: true}))
	require.NoError(t, err)
	stdCards := map[string]*apiv1.Flashcard{}
	for _, c := range stdStart.Msg.GetFlashcards() {
		stdCards[c.GetEntry()] = c
	}
	require.Len(t, stdCards, 5)
	std := func(entry, answer string, skipped bool) *apiv1.SubmitAnswerRequest {
		return &apiv1.SubmitAnswerRequest{NoteId: stdCards[entry].GetNoteId(), Answer: answer, IsSkipped: skipped, ResponseTimeMs: 1000, NotebookName: stdCards[entry].GetNotebookName()}
	}
	stdRes, err := f.h.BatchSubmitAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitAnswersRequest{Answers: []*apiv1.SubmitAnswerRequest{
		std("get the ball rolling", "to begin something", false),
		std("lose one's temper", "wrong: to stay calm", false),
		std("cut corners", "", true),
		std("sleep on it", "  ", false),
		std("make do", "to manage with little", false),
	}}))
	require.NoError(t, err)
	stdAttempts := map[string]int64{}
	for i, entry := range []string{"get the ball rolling", "lose one's temper", "cut corners", "sleep on it", "make do"} {
		r := stdRes.Msg.GetResponses()[i]
		require.Empty(t, r.GetError())
		require.Positive(t, r.GetAttemptId())
		stdAttempts[entry] = r.GetAttemptId()
	}

	standard := rows(t, "standard")
	require.Len(t, standard, 5, "one row per saved attempt")
	for entry, attempt := range stdAttempts {
		assert.Equal(t, attempt, standard[entry].LearningLogID.Int64, "%s links its attempt", entry)
		assert.Equal(t, sentenceNotebook, standard[entry].NotebookID)
		assert.False(t, standard[entry].OverriddenAt.Valid)
		assert.Equal(t, standard[entry].GradedCorrect, standard[entry].FinalCorrect)
	}
	temper := standard["lose one's temper"]
	assert.Equal(t, "to suddenly become angry", temper.ReferenceMeaning)
	assert.Empty(t, temper.Contexts, "a flashcard sends the meaning grader no contexts, so none are recorded")
	assert.Equal(t, "wrong: to stay calm", temper.Answer)
	assert.Equal(t, "model", temper.GradedBy)
	assert.False(t, temper.GraderCorrect)
	assert.False(t, temper.GradedCorrect)
	assert.Equal(t, "mock grader: answer matches the wrong-answer sentinel", temper.GraderReason, "the model's own reason, without the expected answer the app appends")
	assert.Equal(t, []string{"mock", "mock"}, []string{temper.Provider, temper.Model})
	ball := standard["get the ball rolling"]
	assert.Equal(t, "model", ball.GradedBy)
	assert.True(t, ball.GraderCorrect)
	assert.True(t, ball.GradedCorrect)
	assert.Equal(t, "skipped", standard["cut corners"].GradedBy, "Don't know is recorded as decided without the model")
	assert.Empty(t, standard["cut corners"].Provider)
	assert.Equal(t, "empty_answer", standard["sleep on it"].GradedBy)

	// Mark as correct sets the row's final verdict; Undo restores the graded one.
	markCorrect := true
	ovr, err := f.h.OverrideAnswer(ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: stdCards["lose one's temper"].GetNoteId(), QuizType: apiv1.QuizType_QUIZ_TYPE_STANDARD,
		LearnedAt: stdRes.Msg.GetResponses()[1].GetLearnedAt(), AttemptId: stdAttempts["lose one's temper"], MarkCorrect: &markCorrect,
	}))
	require.NoError(t, err)
	temper = rows(t, "standard")["lose one's temper"]
	assert.True(t, temper.FinalCorrect)
	assert.False(t, temper.GradedCorrect)
	assert.True(t, temper.OverriddenAt.Valid)
	_, err = f.h.UndoOverrideAnswer(ctx, connect.NewRequest(&apiv1.UndoOverrideAnswerRequest{
		NoteId: stdCards["lose one's temper"].GetNoteId(), QuizType: apiv1.QuizType_QUIZ_TYPE_STANDARD,
		LearnedAt: stdRes.Msg.GetResponses()[1].GetLearnedAt(), AttemptId: stdAttempts["lose one's temper"],
		OriginalQuality: ovr.Msg.GetOriginalQuality(), OriginalStatus: ovr.Msg.GetOriginalStatus(), OriginalIntervalDays: ovr.Msg.GetOriginalIntervalDays(),
	}))
	require.NoError(t, err)
	temper = rows(t, "standard")["lose one's temper"]
	assert.False(t, temper.FinalCorrect)
	assert.False(t, temper.OverriddenAt.Valid)
	_, err = f.h.OverrideAnswer(ctx, connect.NewRequest(&apiv1.OverrideAnswerRequest{
		NoteId: stdCards["lose one's temper"].GetNoteId(), QuizType: apiv1.QuizType_QUIZ_TYPE_STANDARD,
		LearnedAt: stdRes.Msg.GetResponses()[1].GetLearnedAt(), AttemptId: stdAttempts["lose one's temper"], MarkCorrect: &markCorrect,
	}))
	require.NoError(t, err)
	assert.True(t, rows(t, "standard")["lose one's temper"].FinalCorrect, "marked correct again: kept for the export")

	// Meaning → Word: the matcher, a model "wrong", and a synonym that is only
	// saved (and recorded) on the retry, with both answers.
	revStart, err := f.h.StartReverseQuiz(ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{NotebookIds: ids, IncludeUnstudied: true}))
	require.NoError(t, err)
	// A reverse card shows the meaning, not the word.
	meanings := map[string]string{
		"to wait until the next day before making a decision":        "sleep on it",
		"to do something badly or cheaply to save time or money":     "cut corners",
		"to manage with what you have, even though it is not enough": "make do",
	}
	revCards := map[string]*apiv1.ReverseFlashcard{}
	for _, c := range revStart.Msg.GetFlashcards() {
		if entry, ok := meanings[c.GetMeaning()]; ok {
			revCards[entry] = c
		}
	}
	require.Len(t, revCards, 3)
	rev := func(entry, answer string) *apiv1.SubmitReverseAnswerRequest {
		return &apiv1.SubmitReverseAnswerRequest{NoteId: revCards[entry].GetNoteId(), Answer: answer, ResponseTimeMs: 2000, NotebookName: revCards[entry].GetNotebookName()}
	}
	revRes, err := f.h.BatchSubmitReverseAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitReverseAnswersRequest{Answers: []*apiv1.SubmitReverseAnswerRequest{
		rev("sleep on it", "sleep on it"),
		rev("cut corners", "cut"),
		rev("make do", "wrong word"),
	}}))
	require.NoError(t, err)
	require.Equal(t, "synonym", revRes.Msg.GetResponses()[1].GetClassification())
	reverse := rows(t, "reverse")
	require.Len(t, reverse, 2, "a synonym awaiting the retry saves nothing and records nothing")
	assert.Equal(t, "matcher", reverse["sleep on it"].GradedBy)
	assert.True(t, reverse["sleep on it"].GraderCorrect)
	assert.Equal(t, "same_word", reverse["sleep on it"].GraderClassification)
	assert.Empty(t, reverse["sleep on it"].Provider, "the model was not asked")
	assert.Equal(t, "Exact match.", reverse["sleep on it"].GraderReason)
	assert.Equal(t, jsonList{"sleep on it"}, reverse["sleep on it"].AcceptedForms)
	assert.Equal(t, jsonList{"Don't answer the offer tonight; sleep on it."}, reverse["sleep on it"].Contexts)
	assert.Equal(t, "model", reverse["make do"].GradedBy)
	assert.Equal(t, "wrong", reverse["make do"].GraderClassification)
	assert.Equal(t, revRes.Msg.GetResponses()[2].GetAttemptId(), reverse["make do"].LearningLogID.Int64)

	retry := rev("cut corners", "corners")
	retry.AcceptSynonymAsCorrect = true
	retry.SynonymAnswer = "cut"
	retryRes, err := f.h.BatchSubmitReverseAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitReverseAnswersRequest{Answers: []*apiv1.SubmitReverseAnswerRequest{retry}}))
	require.NoError(t, err)
	require.True(t, retryRes.Msg.GetResponses()[0].GetCorrect())
	corners := rows(t, "reverse")["cut corners"]
	assert.Equal(t, "corners", corners.Answer)
	assert.Equal(t, "cut", corners.FirstAnswer)
	assert.Equal(t, "synonym", corners.GraderClassification)
	assert.False(t, corners.GraderCorrect, "the grader said synonym")
	assert.True(t, corners.GradedCorrect, "the app accepted it on the retry")
	assert.Equal(t, retryRes.Msg.GetResponses()[0].GetAttemptId(), corners.LearningLogID.Int64)

	// Word → Sentence: a word answered right in Word → Meaning.
	sentStart, err := f.h.StartSentenceQuiz(ctx, connect.NewRequest(&apiv1.StartSentenceQuizRequest{NotebookIds: ids}))
	require.NoError(t, err)
	var ballCard *apiv1.SentenceCard
	for _, c := range sentStart.Msg.GetCards() {
		if c.GetEntry() == "get the ball rolling" {
			ballCard = c
		}
	}
	require.NotNil(t, ballCard)
	sentRes, err := f.h.BatchSubmitSentenceAnswers(ctx, connect.NewRequest(&apiv1.BatchSubmitSentenceAnswersRequest{Answers: []*apiv1.SubmitSentenceAnswerRequest{
		{NoteId: ballCard.GetNoteId(), Sentence: "I learned the word get the ball rolling today.", ResponseTimeMs: 20000, NotebookName: ballCard.GetNotebookName()},
	}}))
	require.NoError(t, err)
	require.False(t, sentRes.Msg.GetResponses()[0].GetCorrect())
	sentence := rows(t, "sentence")["get the ball rolling"]
	assert.Equal(t, "I learned the word get the ball rolling today.", sentence.Answer)
	assert.Equal(t, "model", sentence.GradedBy)
	assert.Equal(t, "to start an activity or a process", sentence.ReferenceMeaning)
	assert.Equal(t, sentRes.Msg.GetResponses()[0].GetAttemptId(), sentence.LearningLogID.Int64)

	// Roots: one row per saved target with the typed meaning's verdict;
	// Mark as correct / Undo update it.
	sub := submitPlimtorSkarvus(t, f.h, userID, false)
	roots := rows(t, "root_family")
	require.Len(t, roots, 2)
	plimtor := roots["plimtor"]
	assert.Equal(t, "Greek", plimtor.OriginLanguage)
	assert.Equal(t, rootFamilyNotebook, plimtor.NotebookID)
	assert.Equal(t, "to fear", plimtor.ReferenceMeaning)
	assert.Equal(t, "wrong on purpose", plimtor.Answer)
	assert.False(t, plimtor.GradedCorrect)
	assert.Equal(t, sub.GetFamilies()[0].GetAttemptId(), plimtor.RootFamilyLogID.Int64)
	assert.False(t, plimtor.LearningLogID.Valid)
	assert.True(t, roots["skarvus"].GradedCorrect)
	marked, err := f.h.OverrideRootFamilyMeaning(ctx, connect.NewRequest(&apiv1.OverrideRootFamilyMeaningRequest{AttemptId: plimtor.RootFamilyLogID.Int64, MarkCorrect: true}))
	require.NoError(t, err)
	assert.True(t, rows(t, "root_family")["plimtor"].FinalCorrect)
	_, err = f.h.UndoRootFamilyOverride(ctx, connect.NewRequest(&apiv1.UndoRootFamilyOverrideRequest{AttemptId: plimtor.RootFamilyLogID.Int64, Original: marked.Msg.GetOriginal()}))
	require.NoError(t, err)
	plimtor = rows(t, "root_family")["plimtor"]
	assert.False(t, plimtor.FinalCorrect)
	assert.False(t, plimtor.OverriddenAt.Valid)

	// Relearn records nothing: a word card and a root family round.
	before := gradeCount(t)
	relearn := relearnStart(t, f.h, userID)
	var relearnCard *apiv1.RelearnCard
	for _, c := range relearn.GetCards() {
		if c.GetSourceQuizType() == apiv1.QuizType_QUIZ_TYPE_STANDARD {
			relearnCard = c
		}
	}
	require.NotNil(t, relearnCard, "the Word → Meaning miss is in Relearn")
	_, err = f.h.SubmitRelearnAnswer(ctx, connect.NewRequest(&apiv1.SubmitRelearnAnswerRequest{NoteId: relearnCard.GetNoteId(), Answer: "a meaning"}))
	require.NoError(t, err)
	require.NotEmpty(t, relearn.GetRootFamilyRounds(), "the missed root is in Relearn")
	_, err = f.h.SubmitRelearnRootFamilyRound(ctx, connect.NewRequest(relearnRequest(answer(t, relearn.GetRootFamilyRounds()[0].GetRound(), false))))
	require.NoError(t, err)
	assert.Equal(t, before, gradeCount(t), "Relearn records nothing")
	assert.Zero(t, f.count(t, `SELECT count(*) FROM answer_grades WHERE user_id = $1`, other))

	// The export: the real `langner-admin eval export` command, reading the
	// database named by config.example.yml + DB_* (as the CLI runs).
	dsn, err := url.Parse(os.Getenv(integrationDBEnv))
	require.NoError(t, err)
	password, _ := dsn.User.Password()
	t.Setenv("DB_HOST", dsn.Hostname())
	t.Setenv("DB_PORT", dsn.Port())
	t.Setenv("DB_NAME", strings.TrimPrefix(dsn.Path, "/"))
	t.Setenv("DB_USER", dsn.User.Username())
	t.Setenv("DB_PASSWORD", password)
	oldConfig := clicmd.ConfigFile
	clicmd.ConfigFile = "config.example.yml"
	t.Cleanup(func() { clicmd.ConfigFile = oldConfig })
	export := func(t *testing.T, args ...string) []quiz.EvalCase {
		t.Helper()
		out := filepath.Join(t.TempDir(), "cases.yml")
		cmd := clicmd.NewEvalCommand()
		var stdout strings.Builder
		cmd.SetOut(&stdout)
		cmd.SetArgs(append([]string{"export", "--out", out}, args...))
		require.NoError(t, cmd.Execute())
		assert.Contains(t, stdout.String(), "(private: do not commit it)")
		info, err := os.Stat(out)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the export is private")
		data, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(string(data), "# PRIVATE:"))
		var cases []quiz.EvalCase
		require.NoError(t, yaml.Unmarshal(data, &cases))
		for _, c := range cases {
			require.NoError(t, c.Validate(), "every exported case can be graded")
		}
		return cases
	}

	overridden := export(t, "--user", "answer-grades", "--overridden-only")
	require.Len(t, overridden, 1, "only the answer still marked by the learner")
	assert.Equal(t, "standard", overridden[0].QuizType)
	assert.Equal(t, "lose one's temper", overridden[0].Expression)
	assert.Equal(t, "to suddenly become angry", overridden[0].Meaning)
	assert.Empty(t, overridden[0].Contexts)
	assert.Equal(t, "wrong: to stay calm", overridden[0].Answer)
	require.NotNil(t, overridden[0].Expected)
	assert.True(t, *overridden[0].Expected, "expected = the learner's final verdict")
	assert.Contains(t, overridden[0].Note, "graded by model (mock mock): wrong; marked correct by the learner")

	all := export(t, "--user", strconv.FormatInt(userID, 10), "--since", "2000-01-01")
	byKey := map[string]quiz.EvalCase{}
	for _, c := range all {
		byKey[c.QuizType+"/"+c.Expression] = c
	}
	// 5 standard - "Don't know" - empty answer, 3 reverse, 1 sentence, 2 roots.
	assert.Len(t, all, 9)
	assert.NotContains(t, byKey, "standard/cut corners", "Don't know has nothing to grade")
	assert.NotContains(t, byKey, "standard/sleep on it", "an empty answer has nothing to grade")
	cornersCase := byKey["reverse/cut corners"]
	assert.True(t, cornersCase.AcceptSynonym)
	assert.Equal(t, "corners", cornersCase.Answer)
	assert.True(t, *cornersCase.Expected)
	assert.Contains(t, cornersCase.Note, `first answer "cut" was a synonym`)
	plimtorCase := byKey["root_family/plimtor"]
	assert.Equal(t, "Greek", plimtorCase.Language)
	assert.False(t, *plimtorCase.Expected, "undone: back to the graded verdict")

	assert.Empty(t, export(t, "--user", "answer-grades", "--since", "2999-01-01"))
	cmd := clicmd.NewEvalCommand()
	cmd.SetArgs([]string{"export", "--user", "nobody-by-that-name", "--out", filepath.Join(t.TempDir(), "x.yml")})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	assert.ErrorContains(t, cmd.Execute(), `no user "nobody-by-that-name"`)
}
