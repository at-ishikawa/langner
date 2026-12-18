package server

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/inference"
)

// TestSentenceGradeError pins what the learner sees when sentences can't be
// graded: a plain message with the SNT code of the cause, under the Connect
// status the other quizzes use for it — never the provider's detail.
func TestSentenceGradeError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus connect.Code
		wantMsg    string
	}{
		{"no key", fmt.Errorf("resolve: %w", inference.ErrNoCredential), connect.CodeFailedPrecondition,
			"Couldn't check your sentences. Add an LLM API key in Settings to grade answers. (Error SNT-103)"},
		{"no credits", fmt.Errorf("grade sentences: %w", &inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota", Message: "secret detail"}), connect.CodeResourceExhausted,
			"Couldn't check your sentences. Your API key has no remaining credits — update it in Settings. (Error SNT-104)"},
		{"invalid key", &inference.ProviderError{Provider: "gemini", StatusCode: 401, Code: "invalid_api_key"}, connect.CodeUnauthenticated,
			"Couldn't check your sentences. Your API key was rejected — update it in Settings. (Error SNT-105)"},
		{"outage", errors.New("connection reset by peer"), connect.CodeInternal,
			"Couldn't check your sentences. Checking them failed — try again in a moment. (Error SNT-102)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sentenceGradeError(context.Background(), tt.err)
			assert.Equal(t, tt.wantStatus, got.Code())
			assert.Equal(t, tt.wantMsg, got.Message())

			// A Relearn Word → Sentence card's failure carries the same code.
			coded := apperr.Errorf(sentenceGradeErrorCode(tt.err), "grade relearn sentence: %w", tt.err)
			relearn := relearnGradeError(context.Background(), coded)
			assert.Equal(t, tt.wantStatus, relearn.Code())
			assert.Equal(t, tt.wantMsg, relearn.Message())
		})
	}

	// Every other Relearn card keeps the uncoded mapping.
	other := relearnGradeError(context.Background(), fmt.Errorf("grade: %w", inference.ErrNoCredential))
	assert.Equal(t, mapGradeError(fmt.Errorf("grade: %w", inference.ErrNoCredential)).Message(), other.Message())
}
