package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/inference"
)

// TestRootFamilyError pins the contract of a failed Root Family call: the
// learner sees a plain summary, a hint they can act on and the error code; the
// code and the full detail go to one log line.
func TestRootFamilyError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus connect.Code
		wantMsg    string
		wantCode   string
	}{
		{
			name:       "save failed",
			err:        apperr.Errorf(apperr.RootFamilySaveFailed, "insert 2 root family logs of user 7: %w", errors.New("connection reset")),
			wantStatus: connect.CodeInternal,
			wantMsg:    "Couldn't save this round. (Error RFQ-101)",
			wantCode:   "RFQ-101",
		},
		{
			name:       "stale family",
			err:        apperr.Errorf(apperr.RootFamilyNotFound, "root family %q is not in the notebooks", "nb_secret|glorbare|latin|"),
			wantStatus: connect.CodeNotFound,
			wantMsg:    "Couldn't save this round. The notebook changed since this round started — start the quiz again. (Error RFQ-103)",
			wantCode:   "RFQ-103",
		},
		{
			name:       "malformed sort",
			err:        apperr.Errorf(apperr.RootFamilyInvalidSubmission, "word %q is placed twice", "glorbify"),
			wantStatus: connect.CodeInvalidArgument,
			wantMsg:    "Couldn't save this round. (Error RFQ-105)",
			wantCode:   "RFQ-105",
		},
		{
			name:       "uncoded failure",
			err:        errors.New("unexpected failure"),
			wantStatus: connect.CodeInternal,
			wantMsg:    "Couldn't save this round. (Error RFQ-100)",
			wantCode:   "RFQ-100",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			err := rootFamilyError(auth.WithUserID(context.Background(), 42), msgRootFamilyRoundFailed, tt.err, "families", []string{"nb_secret|glorbare|latin|"})

			assert.Equal(t, tt.wantStatus, err.Code())
			assert.Equal(t, tt.wantMsg, err.Message())
			assert.NotContains(t, err.Message(), "nb_secret", "no internal detail on screen")
			assert.Equal(t, 1, bytes.Count(logs.Bytes(), []byte("\n")), "logged exactly once")
			assert.Contains(t, logs.String(), "code="+tt.wantCode)
			assert.Contains(t, logs.String(), "user_id=42")
			assert.Contains(t, logs.String(), "nb_secret|glorbare|latin|")
			assert.Contains(t, logs.String(), fmt.Sprintf("error=%q", tt.err.Error()), "the log carries the full detail")
		})
	}
}

func TestRootFamilyError_NoAPIKey(t *testing.T) {
	logs := captureLogs(t)
	err := rootFamilyError(context.Background(), msgRootFamilyRoundFailed,
		apperr.Errorf(apperr.RootFamilyGradeFailed, "resolve grader of user 7: %w", inference.ErrNoCredential))
	assert.Equal(t, connect.CodeFailedPrecondition, err.Code(), "the actionable no-key message every quiz shows")
	assert.Contains(t, logs.String(), "code=RFQ-108")
}
