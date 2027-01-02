package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// What the user sees, before the error code, when a transfer action fails.
const (
	msgTransferFailed        = "The notebook wasn't transferred."
	msgTransferListFailed    = "Couldn't load your notebook transfers."
	msgTransferAcceptFailed  = "Couldn't accept this notebook."
	msgTransferDeclineFailed = "Couldn't decline this notebook."
	msgTransferCancelFailed  = "Couldn't cancel this transfer."
)

// TransferNotebook hands a notebook the caller owns to the admin (at once) or
// to another user, who must accept (see notebook.TransferStore).
func (h *NotebookHandler) TransferNotebook(
	ctx context.Context,
	req *connect.Request[apiv1.TransferNotebookRequest],
) (*connect.Response[apiv1.TransferNotebookResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.Msg.GetNotebookId())
	toUsername := strings.TrimSpace(req.Msg.GetToUsername())
	toAdmin := req.Msg.GetToAdmin()
	attrs := []any{"notebook_id", id, "to_username", toUsername, "to_admin", toAdmin}
	if id == "" || (toUsername == "") == !toAdmin {
		return nil, transferError(ctx, msgTransferFailed, apperr.Errorf(apperr.NotebookTransferInvalid,
			"invalid request: notebook id %q, to_username %q, to_admin %t", id, toUsername, toAdmin), attrs...)
	}
	store, err := h.transferStore()
	if err != nil {
		return nil, transferError(ctx, msgTransferFailed, err, attrs...)
	}
	result, err := store.TransferNotebook(ctx, id, userID, toUsername, toAdmin)
	if err != nil {
		return nil, transferError(ctx, msgTransferFailed, err, attrs...)
	}
	return connect.NewResponse(&apiv1.TransferNotebookResponse{
		NotebookId: id, ToUsername: result.ToUsername, Transferred: result.Transferred,
	}), nil
}

// ListNotebookTransfers lists the pending transfers the caller received and
// sent.
func (h *NotebookHandler) ListNotebookTransfers(
	ctx context.Context,
	_ *connect.Request[apiv1.ListNotebookTransfersRequest],
) (*connect.Response[apiv1.ListNotebookTransfersResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	store, err := h.transferStore()
	if err != nil {
		return nil, transferError(ctx, msgTransferListFailed, err)
	}
	incoming, outgoing, err := store.ListTransfers(ctx, userID)
	if err != nil {
		return nil, transferError(ctx, msgTransferListFailed, err)
	}
	return connect.NewResponse(&apiv1.ListNotebookTransfersResponse{
		Incoming: transfersToProto(incoming), Outgoing: transfersToProto(outgoing),
	}), nil
}

// RespondNotebookTransfer accepts or declines a transfer sent to the caller.
func (h *NotebookHandler) RespondNotebookTransfer(
	ctx context.Context,
	req *connect.Request[apiv1.RespondNotebookTransferRequest],
) (*connect.Response[apiv1.RespondNotebookTransferResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.Msg.GetNotebookId())
	accept := req.Msg.GetAccept()
	summary := msgTransferDeclineFailed
	if accept {
		summary = msgTransferAcceptFailed
	}
	attrs := []any{"notebook_id", id, "accept", accept}
	if id == "" {
		return nil, transferError(ctx, summary, apperr.Errorf(apperr.NotebookTransferInvalid, "notebook id is empty"), attrs...)
	}
	store, err := h.transferStore()
	if err != nil {
		return nil, transferError(ctx, summary, err, attrs...)
	}
	if err := store.RespondToTransfer(ctx, id, userID, accept); err != nil {
		return nil, transferError(ctx, summary, err, attrs...)
	}
	return connect.NewResponse(&apiv1.RespondNotebookTransferResponse{NotebookId: id, Accepted: accept}), nil
}

// CancelNotebookTransfer withdraws a transfer the caller sent.
func (h *NotebookHandler) CancelNotebookTransfer(
	ctx context.Context,
	req *connect.Request[apiv1.CancelNotebookTransferRequest],
) (*connect.Response[apiv1.CancelNotebookTransferResponse], error) {
	userID, err := requireUserID(ctx)
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.Msg.GetNotebookId())
	attrs := []any{"notebook_id", id}
	if id == "" {
		return nil, transferError(ctx, msgTransferCancelFailed, apperr.Errorf(apperr.NotebookTransferInvalid, "notebook id is empty"), attrs...)
	}
	store, err := h.transferStore()
	if err != nil {
		return nil, transferError(ctx, msgTransferCancelFailed, err, attrs...)
	}
	if err := store.CancelTransfer(ctx, id, userID); err != nil {
		return nil, transferError(ctx, msgTransferCancelFailed, err, attrs...)
	}
	return connect.NewResponse(&apiv1.CancelNotebookTransferResponse{NotebookId: id}), nil
}

func (h *NotebookHandler) transferStore() (*notebook.TransferStore, error) {
	if h.db == nil {
		return nil, apperr.Errorf(apperr.NotebookTransferFailed, "notebook transfers require a configured database")
	}
	return notebook.NewTransferStore(h.db), nil
}

func transfersToProto(transfers []notebook.NotebookTransfer) []*apiv1.NotebookTransfer {
	out := make([]*apiv1.NotebookTransfer, 0, len(transfers))
	for _, t := range transfers {
		out = append(out, &apiv1.NotebookTransfer{
			NotebookId:   t.NotebookID,
			NotebookName: t.NotebookName,
			FromUsername: t.FromUsername,
			ToUsername:   t.ToUsername,
			CreatedAt:    t.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return out
}

// transferError is the RPC error for a failed transfer action: the plain
// message with its NBT code; the detail goes to the server log only.
func transferError(ctx context.Context, summary string, err error, attrs ...any) *connect.Error {
	status := connect.CodeInternal
	switch apperr.CodeOf(err) {
	case apperr.NotebookTransferInvalid, apperr.NotebookTransferToSelf:
		status = connect.CodeInvalidArgument
	case apperr.NotebookTransferNotFound, apperr.NotebookTransferUnknownUser, apperr.NotebookTransferNoRequest:
		status = connect.CodeNotFound
	case apperr.NotebookTransferNotOwner:
		status = connect.CodePermissionDenied
	case apperr.NotebookTransferNoAdmin, apperr.NotebookTransferStale:
		status = connect.CodeFailedPrecondition
	}
	return connect.NewError(status, errors.New(failureMessage(ctx, summary, apperr.NotebookTransferFailed, err, attrs...)))
}
