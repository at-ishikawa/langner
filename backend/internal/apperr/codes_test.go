package apperr

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRootFamilyCodes pins how a Root Family quiz failure reads: the code
// survives wrapping, the detail keeps its cause, and the learner's message is
// the summary, the code's hint (when it has one) and the code.
func TestRootFamilyCodes(t *testing.T) {
	cause := errors.New("connection reset")
	err := fmt.Errorf("save: %w", Errorf(RootFamilySaveFailed, "insert root family logs for user %d: %w", 7, cause))
	assert.Equal(t, RootFamilySaveFailed, CodeOf(err), "the code survives wrapping")
	assert.ErrorIs(t, err, cause, "the detail keeps the wrapped cause")
	assert.EqualError(t, err, "save: insert root family logs for user 7: connection reset")

	tests := []struct {
		name    string
		summary string
		code    Code
		want    string
	}{
		{name: "no hint", summary: "Couldn't save this round.", code: RootFamilySaveFailed, want: "Couldn't save this round. (Error RFQ-101)"},
		{name: "with hint", summary: "Couldn't save this round.", code: RootFamilyNotFound,
			want: "Couldn't save this round. The notebook changed since this round started — start the quiz again. (Error RFQ-103)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Message(tt.summary, tt.code))
		})
	}
}

// TestPronunciationCodes pins what the learner reads when a root can't be
// played: the cause they can fix (add or update a key) comes with the code.
func TestPronunciationCodes(t *testing.T) {
	tests := []struct {
		code Code
		want string
	}{
		{code: PronunciationNoKey, want: "Couldn't play this pronunciation. It hasn't been generated yet — add an API key in Settings to generate it. (Error PRN-101)"},
		{code: PronunciationGenerationFailed, want: "Couldn't play this pronunciation. Generating it failed — try again in a moment. (Error PRN-102)"},
		{code: PronunciationKeyNoCredits, want: "Couldn't play this pronunciation. Your API key has no remaining credits — update it in Settings. (Error PRN-105)"},
		{code: PronunciationKeyInvalid, want: "Couldn't play this pronunciation. Your API key was rejected — update it in Settings. (Error PRN-106)"},
		{code: PronunciationStorageFailed, want: "Couldn't play this pronunciation. (Error PRN-104)"},
	}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			assert.Equal(t, tt.want, Message("Couldn't play this pronunciation.", tt.code))
		})
	}
}

// TestSentenceCodes pins what the learner reads when Word → Sentence fails: the
// cause they can fix (add or update a key, try again) comes with the code.
func TestSentenceCodes(t *testing.T) {
	const summary = "Couldn't check your sentences."
	tests := []struct {
		code Code
		want string
	}{
		{code: SentenceGradeFailed, want: summary + " Checking them failed — try again in a moment. (Error SNT-102)"},
		{code: SentenceNoKey, want: summary + " Add an LLM API key in Settings to grade answers. (Error SNT-103)"},
		{code: SentenceKeyNoCredits, want: summary + " Your API key has no remaining credits — update it in Settings. (Error SNT-104)"},
		{code: SentenceKeyInvalid, want: summary + " Your API key was rejected — update it in Settings. (Error SNT-105)"},
		{code: SentenceSaveFailed, want: summary + " (Error SNT-106)"},
	}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			assert.Equal(t, tt.want, Message(summary, tt.code))
		})
	}
}

// TestNotebookVisibilityCodes pins what an author reads when a notebook's
// visibility can't be changed.
func TestNotebookVisibilityCodes(t *testing.T) {
	tests := []struct {
		code Code
		want string
	}{
		{code: NotebookVisibilityNotOwner, want: "Couldn't change who sees this notebook. Only the notebook's owner can change who sees it. (Error NBV-101)"},
		{code: NotebookVisibilityNotFound, want: "Couldn't change who sees this notebook. No notebook has this id — find yours with langner notebooks list. (Error NBV-102)"},
		{code: NotebookVisibilityInvalid, want: "Couldn't change who sees this notebook. Choose public or private. (Error NBV-103)"},
		{code: NotebookVisibilityFailed, want: "Couldn't change who sees this notebook. (Error NBV-100)"},
	}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			assert.Equal(t, tt.want, Message("Couldn't change who sees this notebook.", tt.code))
		})
	}
}
