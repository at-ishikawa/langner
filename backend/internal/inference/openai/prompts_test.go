package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/inference"
)

func TestWithPromptVersion(t *testing.T) {
	tests := []struct {
		name    string
		version string
		wantErr string
	}{
		{name: "v1 is known", version: "v1"},
		{name: "v2 is known", version: "v2"},
		{name: "unknown version is an error", version: "v9", wantErr: `unknown prompt version "v9" (known: v1, v2)`},
		{name: "empty version is an error", version: "", wantErr: `unknown prompt version ""`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opt, err := WithPromptVersion(tt.version)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Nil(t, opt)
				return
			}
			require.NoError(t, err)
			client := NewClient("key", "gpt-4", 0, opt)
			assert.Equal(t, tt.version, client.GraderInfo().PromptVersion)
		})
	}
}

func TestClient_GraderInfo(t *testing.T) {
	tests := []struct {
		name   string
		client *Client
		want   inference.GraderInfo
	}{
		{
			name:   "default provider and prompt version",
			client: NewClient("key", "gpt-4", 0),
			want:   inference.GraderInfo{Provider: "openai", Model: "gpt-4", PromptVersion: "v1"},
		},
		{
			name:   "named provider",
			client: NewClient("key", "gemini-x", 0, WithProvider("gemini")),
			want:   inference.GraderInfo{Provider: "gemini", Model: "gemini-x", PromptVersion: "v1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.client.GraderInfo())
			assert.Equal(t, tt.want, inference.DescribeGrader(tt.client))
		})
	}
}

// TestClient_PromptVersionSelectsPrompts checks every grader sends the system
// prompt of the client's version: v1 sends the current prompts, and a second
// version (registered here for the test, the way a new version is added to
// promptVersions) sends its own.
func TestClient_PromptVersionSelectsPrompts(t *testing.T) {
	promptVersions["test-v2"] = gradingPrompts{
		meaningSystem:      "meaning v2",
		reverseSystem:      "reverse v2",
		reverseBatchSystem: "reverse batch v2",
		sentenceSystem:     "sentence v2",
	}
	t.Cleanup(func() { delete(promptVersions, "test-v2") })

	type replies struct{ meaning, reverse, reverseBatch, sentence string }
	reply := replies{
		meaning:      `[{"expression":"break the ice","meaning":"m","answers":[{"correct":true,"context":"","reason":"ok"}]}]`,
		reverse:      `{"classification":"same_word","reason":"ok","quality":5}`,
		reverseBatch: `[{"index":0,"classification":"same_word","reason":"ok","quality":5}]`,
		sentence:     `[{"index":0,"correct":true,"reason":"ok","corrected_sentence":"s","grammar_note":"","quality":4}]`,
	}
	tests := []struct {
		version string
		want    replies
		// wantExamples is the number of few-shot example pairs sent with the
		// meaning grader.
		wantExamples int
	}{
		{
			version: "v1",
			want: replies{
				meaning: meaningSystemPromptV1, reverse: validateWordFormSystemPromptV1,
				reverseBatch: validateWordFormBatchSystemPromptV1, sentence: gradeSentencesSystemPromptV1,
			},
			wantExamples: len(meaningExamplesV1),
		},
		{
			version: "v2",
			want: replies{
				meaning: meaningSystemPromptV1, reverse: validateWordFormSystemPromptV2,
				reverseBatch: validateWordFormBatchSystemPromptV2, sentence: gradeSentencesSystemPromptV1,
			},
			wantExamples: len(meaningExamplesV1),
		},
		{
			version: "test-v2",
			want:    replies{meaning: "meaning v2", reverse: "reverse v2", reverseBatch: "reverse batch v2", sentence: "sentence v2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			var got []ChatCompletionRequest
			var next string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req ChatCompletionRequest
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				got = append(got, req)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(ChatCompletionResponse{
					Choices: []Choice{{Message: ChoiceMessage{Role: RoleAssistant, Content: next}}},
				})
			}))
			t.Cleanup(server.Close)
			opt, err := WithPromptVersion(tt.version)
			require.NoError(t, err)
			client := NewClient("key", "gpt-4", 0, WithBaseURL(server.URL), opt)
			ctx := context.Background()

			next = reply.meaning
			_, err = client.AnswerMeanings(ctx, inference.AnswerMeaningsRequest{Expressions: []inference.Expression{
				{Expression: "break the ice", Meaning: "to ease tension", ReferenceMeaning: "to make people feel relaxed"},
			}})
			require.NoError(t, err)
			next = reply.reverse
			_, err = client.ValidateWordForm(ctx, inference.ValidateWordFormRequest{Expected: "break the ice", UserAnswer: "break the ice"})
			require.NoError(t, err)
			next = reply.reverseBatch
			_, err = client.ValidateWordFormBatch(ctx, []inference.ValidateWordFormRequest{{Expected: "break the ice", UserAnswer: "break the ice"}})
			require.NoError(t, err)
			next = reply.sentence
			_, err = client.GradeSentences(ctx, []inference.GradeSentenceRequest{{Word: "break the ice", Meaning: "m", Sentence: "s"}})
			require.NoError(t, err)

			require.Len(t, got, 4)
			assert.Equal(t, tt.want.meaning, got[0].Messages[0].Content)
			assert.Len(t, got[0].Messages, 2+2*tt.wantExamples, "system prompt, the version's examples, the request")
			assert.Equal(t, tt.want.reverse, got[1].Messages[0].Content)
			assert.Equal(t, tt.want.reverseBatch, got[2].Messages[0].Content)
			assert.Equal(t, tt.want.sentence, got[3].Messages[0].Content)
		})
	}
}

func TestPromptVersions(t *testing.T) {
	assert.Equal(t, []string{"v1", "v2"}, PromptVersions())
	assert.Equal(t, PromptVersionV1, DefaultPromptVersion)
}
