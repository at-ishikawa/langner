package clicmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// pagedGrades is an AnswerGradeRepository serving grades in pages, recording
// each query.
type pagedGrades struct {
	learning.AnswerGradeRepository
	grades  []learning.AnswerGrade
	queries []learning.AnswerGradeQuery
}

func (p *pagedGrades) FindPage(_ context.Context, q learning.AnswerGradeQuery) ([]learning.AnswerGrade, error) {
	p.queries = append(p.queries, q)
	start := 0
	for i, g := range p.grades {
		if q.After.ID == g.ID {
			start = i + 1
		}
	}
	return p.grades[start:min(start+q.Limit, len(p.grades))], nil
}

func TestExportCases(t *testing.T) {
	day := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	overridden := day.Add(time.Minute)
	grades := []learning.AnswerGrade{
		{ID: 1, QuizType: "standard", Expression: "break the ice", ReferenceMeaning: "to make people feel relaxed",
			Contexts: []string{"She told a joke to break the ice."}, Answer: "to ease tension", GradedBy: "model",
			GraderReason: "too vague", Provider: "openai", Model: "gpt-4o-mini", PromptVersion: "v1",
			FinalCorrect: true, OverriddenAt: &overridden, CreatedAt: day},
		{ID: 2, QuizType: "standard", Expression: "cold feet", ReferenceMeaning: "nervousness", GradedBy: "skipped", CreatedAt: day},
		{ID: 3, QuizType: "reverse", Expression: "give up", ReferenceMeaning: "to stop trying", AcceptedForms: []string{"give up", "gave up"},
			Answer: "quit", FirstAnswer: "surrender", GradedBy: "model", GraderClassification: "synonym", Provider: "openai", Model: "gpt-4o-mini",
			PromptVersion: "v1", GradedCorrect: true, FinalCorrect: true, CreatedAt: day},
		{ID: 4, QuizType: "standard", Expression: "cold feet", ReferenceMeaning: "nervousness", GradedBy: "empty_answer", CreatedAt: day},
		{ID: 5, QuizType: "root_family", Expression: "facere", OriginLanguage: "Latin", OriginSense: "make", ReferenceMeaning: "to make",
			Answer: "to do", GradedBy: "model", GraderCorrect: true, Provider: "mock", Model: "mock", GradedCorrect: true, FinalCorrect: true, CreatedAt: day},
		{ID: 6, QuizType: "root_family", Expression: "ducere", ReferenceMeaning: "to lead", GradedBy: "no_group", CreatedAt: day},
		{ID: 7, QuizType: "reverse", Expression: "call it a day", ReferenceMeaning: "to stop working", Answer: "called it a day",
			GradedBy: "matcher", GraderCorrect: true, GraderClassification: "same_word", GradedCorrect: true, FinalCorrect: true, CreatedAt: day},
		{ID: 8, QuizType: "standard", Expression: "hit the road", Answer: "to leave", GradedBy: "model", GraderCorrect: true,
			Provider: "openai", Model: "gpt-4o-mini", GradedCorrect: true, FinalCorrect: true, CreatedAt: day},
	}
	repo := &pagedGrades{grades: grades}
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	n, err := exportCases(context.Background(), repo, exportCasesOptions{userID: 9, since: since, overriddenOnly: true, pageSize: 2}, &out)
	require.NoError(t, err)
	assert.Equal(t, 4, n, "Don't know, empty answers, unmatched Roots families and words with no meaning have nothing to grade")

	require.Len(t, repo.queries, 5, "pages of 2 until a short page")
	for _, q := range repo.queries {
		assert.Equal(t, int64(9), q.UserID)
		assert.True(t, q.OverriddenOnly)
		assert.Equal(t, since, q.Since)
		assert.Equal(t, 2, q.Limit)
	}
	assert.Equal(t, learning.AnswerGradeCursor{CreatedAt: day, ID: 6}, repo.queries[3].After)
	assert.Equal(t, learning.AnswerGradeCursor{CreatedAt: day, ID: 8}, repo.queries[4].After)

	assert.Contains(t, out.String(), "# PRIVATE:")
	var got []quiz.EvalCase
	require.NoError(t, yaml.Unmarshal(out.Bytes(), &got))
	yes := true
	assert.Equal(t, []quiz.EvalCase{
		{QuizType: "standard", Expression: "break the ice", Meaning: "to make people feel relaxed", Contexts: []string{"She told a joke to break the ice."},
			Answer: "to ease tension", Expected: &yes,
			Note: "answered 2026-12-20; graded by model (openai gpt-4o-mini, prompt v1): wrong; marked correct by the learner"},
		{QuizType: "reverse", Expression: "give up", Meaning: "to stop trying", AcceptedForms: []string{"give up", "gave up"}, AcceptSynonym: true,
			Answer: "quit", Expected: &yes,
			Note: `answered 2026-12-20; graded by model (openai gpt-4o-mini, prompt v1): synonym; first answer "surrender" was a synonym`},
		{QuizType: "root_family", Expression: "facere", Language: "Latin", Meaning: "to make", Answer: "to do", Expected: &yes,
			Note: "answered 2026-12-20; graded by model (mock mock): correct; sense make"},
		{QuizType: "reverse", Expression: "call it a day", Meaning: "to stop working", Answer: "called it a day", Expected: &yes,
			Note: "answered 2026-12-20; graded by matcher: same_word"},
	}, got)
	for _, c := range got {
		assert.NoError(t, c.Validate(), "an exported case can be graded")
	}

	t.Run("nothing to export is an empty list", func(t *testing.T) {
		var out bytes.Buffer
		n, err := exportCases(context.Background(), &pagedGrades{}, exportCasesOptions{pageSize: 2}, &out)
		require.NoError(t, err)
		assert.Zero(t, n)
		var got []quiz.EvalCase
		require.NoError(t, yaml.Unmarshal(out.Bytes(), &got))
		assert.Empty(t, got)
	})
}

func TestLearnerOrSignedIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/me" && r.Header.Get("Authorization") == "Bearer good" {
			_ = json.NewEncoder(w).Encode(MeResponse{Authenticated: true, Username: "my-handle"})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	signIn := func(t *testing.T, token string) {
		t.Helper()
		withTempConfigHome(t)
		t.Setenv("LANGNER_TOKEN", "")
		t.Setenv("LANGNER_SERVER", srv.URL)
		if token == "" {
			return
		}
		store, err := LoadCredentials()
		require.NoError(t, err)
		store.Set(srv.URL, ServerCredentials{AccessToken: token, AccessTokenExpiresAt: time.Now().Add(time.Hour)}, true)
		require.NoError(t, store.Save())
	}

	t.Run("--user wins and nothing is looked up", func(t *testing.T) {
		signIn(t, "")
		var msg bytes.Buffer
		user, err := learnerOrSignedIn(context.Background(), "someone-else", &msg)
		require.NoError(t, err)
		assert.Equal(t, "someone-else", user)
		assert.Empty(t, msg.String())
	})
	t.Run("no --user: the user langner login is signed in as", func(t *testing.T) {
		signIn(t, "good")
		var msg bytes.Buffer
		user, err := learnerOrSignedIn(context.Background(), "", &msg)
		require.NoError(t, err)
		assert.Equal(t, "my-handle", user)
		assert.Equal(t, "Learner: my-handle, signed in to "+srv.URL+" with 'langner login' (pass --user to choose another).\n", msg.String())
	})
	t.Run("not signed in", func(t *testing.T) {
		signIn(t, "")
		_, err := learnerOrSignedIn(context.Background(), "", &bytes.Buffer{})
		assert.ErrorContains(t, err, "no --user given, and the signed-in user can't be used: not logged in to "+srv.URL)
	})
	t.Run("signed-in token rejected by the server", func(t *testing.T) {
		signIn(t, "revoked")
		_, err := learnerOrSignedIn(context.Background(), "", &bytes.Buffer{})
		assert.ErrorContains(t, err, "not logged in to "+srv.URL)
	})
}
