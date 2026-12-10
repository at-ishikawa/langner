package server

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/auth"
	"github.com/at-ishikawa/langner/internal/pronunciation"
)

const msgPronunciationFailed = "Couldn't play this pronunciation."

// SetPronunciationService installs the root pronunciation service. Without it
// GetPronunciation fails with PRN-100.
func (h *QuizHandler) SetPronunciationService(svc *pronunciation.Service) {
	h.pronunciation = svc
}

// GetPronunciation returns a root's stored pronunciation, generating it with
// the signed-in learner's own key on the first request anywhere.
func (h *QuizHandler) GetPronunciation(ctx context.Context, req *connect.Request[apiv1.GetPronunciationRequest]) (*connect.Response[apiv1.GetPronunciationResponse], error) {
	attrs := []any{"language", req.Msg.GetLanguage(), "text", req.Msg.GetText()}
	if err := validateRequest(req.Msg); err != nil {
		return nil, pronunciationError(ctx, apperr.Errorf(apperr.PronunciationInvalidRequest, "validate: %w", err), attrs...)
	}
	if h.pronunciation == nil {
		return nil, pronunciationError(ctx, errors.New("no pronunciation store configured (no database)"), attrs...)
	}
	userID, _ := auth.UserIDFromContext(ctx)
	audio, err := h.pronunciation.Get(ctx, userID, req.Msg.GetLanguage(), req.Msg.GetText())
	if err != nil {
		return nil, pronunciationError(ctx, err, attrs...)
	}
	return connect.NewResponse(&apiv1.GetPronunciationResponse{Audio: audio.Data, MimeType: audio.MimeType}), nil
}

// pronunciationError is the RPC error for a failed pronunciation: the
// learner's message with its PRN code (see failureMessage). A cause the
// learner fixes in Settings is FailedPrecondition / ResourceExhausted — never
// Unauthenticated, which the web app treats as a signed-out session.
func pronunciationError(ctx context.Context, err error, attrs ...any) *connect.Error {
	status := connect.CodeInternal
	switch apperr.CodeOf(err) {
	case apperr.PronunciationInvalidRequest:
		status = connect.CodeInvalidArgument
	case apperr.PronunciationNoKey, apperr.PronunciationKeyInvalid:
		status = connect.CodeFailedPrecondition
	case apperr.PronunciationKeyNoCredits:
		status = connect.CodeResourceExhausted
	case apperr.PronunciationGenerationFailed:
		status = connect.CodeUnavailable
	}
	return connect.NewError(status, errors.New(failureMessage(ctx, msgPronunciationFailed, apperr.PronunciationFailed, err, attrs...)))
}
