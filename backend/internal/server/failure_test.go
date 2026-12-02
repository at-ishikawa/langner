package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// captureLogs sends the default slog logger to the returned buffer (text
// format, key=value) for the rest of the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// rpcMessage is the message of a Connect error — what the frontend shows.
func rpcMessage(t *testing.T, err error) string {
	t.Helper()
	var ce *connect.Error
	require.True(t, errors.As(err, &ce), "want a *connect.Error, got %T", err)
	return ce.Message()
}

// TestActionError pins the contract of a failed result-card action: the
// learner sees only the plain summary, a hint they can act on, and the error
// code; the code and the full detail (ids, notebook, dates) go to one log line.
func TestActionError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus connect.Code
		wantMsg    string
		wantCode   string
	}{
		{
			name:       "missing attempt",
			err:        learning.NotFound(apperr.OverrideDBNoAttemptOnDate, "the database has no notebook attempt of %q dated %s", "break the ice", "2026-06-29"),
			wantStatus: connect.CodeNotFound,
			wantMsg:    "Couldn't mark this answer correct. (Error OVR-107)",
			wantCode:   "OVR-107",
		},
		{
			name:       "not the latest attempt",
			err:        fmt.Errorf("override: %w", quiz.ErrOverrideNotLatest),
			wantStatus: connect.CodeFailedPrecondition,
			wantMsg:    "Couldn't mark this answer correct. Only the latest answer to a word can be changed. (Error OVR-103)",
			wantCode:   "OVR-103",
		},
		{
			name:       "attempt of another quiz type",
			err:        apperr.Errorf(apperr.OverrideAttemptWrongQuizType, "learning log 7 is a reverse attempt: %w", quiz.ErrOverrideWrongQuizType),
			wantStatus: connect.CodeInvalidArgument,
			wantMsg:    "Couldn't mark this answer correct. (Error OVR-110)",
			wantCode:   "OVR-110",
		},
		{
			name:       "unknown word id",
			err:        connect.NewError(connect.CodeNotFound, apperr.Errorf(apperr.ActionUnknownID, "note %d is in no quiz session store", 4242)),
			wantStatus: connect.CodeNotFound,
			wantMsg:    "Couldn't mark this answer correct. This quiz session has expired — start the quiz again. (Error ACT-103)",
			wantCode:   "ACT-103",
		},
		{
			name:       "unexpected failure",
			err:        errors.New(`load learning history for "nb_secret": connection reset`),
			wantStatus: connect.CodeInternal,
			wantMsg:    "Couldn't mark this answer correct. (Error OVR-100)",
			wantCode:   "OVR-100",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			err := actionError(context.Background(), msgMarkCorrectFailed, tt.err, "note_id", int64(4242), "sense_id", "sense-xyz")

			assert.Equal(t, tt.wantStatus, err.Code())
			assert.Equal(t, tt.wantMsg, err.Message())
			assert.Equal(t, 1, bytes.Count(logs.Bytes(), []byte("\n")), "logged exactly once")
			assert.Contains(t, logs.String(), "code="+tt.wantCode)
			assert.Contains(t, logs.String(), "note_id=4242")
			assert.Contains(t, logs.String(), "sense_id=sense-xyz")
			assert.Contains(t, logs.String(), fmt.Sprintf("error=%q", tt.err.Error()), "the log carries the full detail")
		})
	}
}
