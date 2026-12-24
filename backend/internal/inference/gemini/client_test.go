package gemini_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/inference/gemini"
	"github.com/at-ishikawa/langner/internal/inference/openai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClient(t *testing.T) {
	client := gemini.NewClient("test-key", "gemini-2.0-flash", 3)
	require.NotNil(t, client)
	defer func() { _ = client.Close() }()

	// The adapter must implement the shared inference.Client interface.
	var _ inference.Client = client

	// It reuses the shared openai.Client but points at Gemini's
	// OpenAI-compatible endpoint, and passes through the configured model.
	assert.Equal(t, "gemini-2.0-flash", client.GetModel())
	assert.Equal(t, gemini.DefaultBaseURL, client.BaseURL())
	assert.Equal(t, inference.GraderInfo{Provider: "gemini", Model: "gemini-2.0-flash", PromptVersion: "v1"}, client.GraderInfo())

	// Options pass through to the shared client.
	opt, err := openai.WithPromptVersion("v1")
	require.NoError(t, err)
	withOpt := gemini.NewClient("test-key", "gemini-2.0-flash", 3, opt)
	assert.Equal(t, gemini.DefaultBaseURL, withOpt.BaseURL())
	assert.Equal(t, "gemini", withOpt.GraderInfo().Provider)
}

// TestClient_GradeSentences_GeminiEndpoint grades sentences against a fake
// Gemini OpenAI-compatible endpoint (the same client gemini.NewClient builds,
// pointed at the fake): the request reaches <base>/chat/completions with the
// key as a bearer token, and Gemini's fenced, reordered array is mapped back to
// input order.
func TestClient_GradeSentences_GeminiEndpoint(t *testing.T) {
	var gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		content := "Here are the grades:\n```json\n[" +
			`{"index":1,"correct":true,"reason":"ok","corrected_sentence":"He lost his temper.","grammar_note":"","quality":4},` +
			`{"index":0,"correct":false,"reason":"You only quote it.","corrected_sentence":"\"Break the ice.\"","grammar_note":"","quality":1}` +
			"]\n```"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(openai.ChatCompletionResponse{
			Choices: []openai.Choice{{Message: openai.ChoiceMessage{Role: openai.RoleAssistant, Content: content}}},
		})
	}))
	defer server.Close()

	client := openai.NewClient("gemini-key", "gemini-2.0-flash", 0, openai.WithBaseURL(server.URL))
	got, err := client.GradeSentences(context.Background(), []inference.GradeSentenceRequest{
		{Word: "break the ice", Meaning: "to make people feel relaxed", Sentence: "\"Break the ice.\""},
		{Word: "lose one's temper", Meaning: "to become angry", Sentence: "He lost his temper."},
	})
	require.NoError(t, err)
	assert.Equal(t, "/chat/completions", gotPath)
	assert.Equal(t, "Bearer gemini-key", gotAuth)
	require.Len(t, got, 2)
	assert.False(t, got[0].Correct)
	assert.True(t, got[1].Correct)
	assert.Equal(t, "He lost his temper.", got[1].CorrectedSentence)
}
