package server

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/quiz"
)

// What the learner sees for a failed action or answer, before the error code.
const (
	msgMarkCorrectFailed   = "Couldn't mark this answer correct."
	msgMarkIncorrectFailed = "Couldn't mark this answer incorrect."
	msgUndoFailed          = "Couldn't undo this change."
	msgExcludeFailed       = "Couldn't exclude this word."
	msgResumeFailed        = "Couldn't resume this word."
	msgAnswerNotSaved      = "This answer wasn't saved."
	msgAnswerNotChecked    = "Couldn't check this answer."
)

// failureMessage logs err once — its error code, its detail, the user id and
// the identifiers in attrs — and returns what the learner sees: summary plus
// the code (apperr.Message), never err's detail. An err without a code gets
// fallback.
func failureMessage(ctx context.Context, summary string, fallback apperr.Code, err error, attrs ...any) string {
	code := apperr.CodeOf(err)
	if code == apperr.Unknown {
		code = fallback
	}
	userID, _ := auth.UserIDFromContext(ctx)
	slog.ErrorContext(ctx, summary, append([]any{"code", code, "error", err, "user_id", userID}, attrs...)...)
	return apperr.Message(summary, code)
}

// actionError is the RPC error for a failed result-card action (Mark as
// correct / incorrect, Undo, Exclude, Resume): the learner's message with the
// error code (see failureMessage). A missing word or attempt is NotFound, an
// attempt that isn't the newest is FailedPrecondition, an attempt of another
// quiz type is InvalidArgument, and anything else
// unexpected is Internal with code OVR-100.
func actionError(ctx context.Context, summary string, err error, attrs ...any) *connect.Error {
	status := connect.CodeInternal
	switch {
	case errors.Is(err, quiz.ErrOverrideNotLatest):
		status = connect.CodeFailedPrecondition
	case errors.Is(err, learning.ErrLogNotFound):
		status = connect.CodeNotFound
	case errors.Is(err, quiz.ErrOverrideWrongQuizType):
		status = connect.CodeInvalidArgument
	case connect.CodeOf(err) != connect.CodeUnknown:
		status = connect.CodeOf(err)
	}
	return connect.NewError(status, errors.New(failureMessage(ctx, summary, apperr.OverrideFailed, err, attrs...)))
}
