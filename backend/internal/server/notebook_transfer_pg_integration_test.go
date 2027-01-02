package server

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/dbseed"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/testutil"
)

// These tests hand the example open-words notebook to new owners through the
// notebook RPCs, on the server's own construction from config.example.yml.

// seedAdmin creates an account marked users.is_admin and returns its id.
func seedAdmin(t *testing.T, f sourcesFixture) int64 {
	t.Helper()
	id, err := dbseed.SeedUser(context.Background(), f.db, "sources-admin", "")
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE users SET is_admin = true WHERE id = $1`, id)
	require.NoError(t, err)
	return id
}

func ownerOf(t *testing.T, f sourcesFixture, nbID string) int64 {
	t.Helper()
	var owner int64
	require.NoError(t, f.db.Get(&owner, `SELECT owner_user_id FROM notebooks WHERE notebook_id = $1`, nbID))
	return owner
}

// requireCode asserts err is a connect error with code and the plain message
// ending in the NBT error code.
func requireCode(t *testing.T, err error, status connect.Code, code string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, status, connect.CodeOf(err), err.Error())
	assert.Contains(t, err.Error(), "(Error "+code+")")
}

func TestTransferNotebook_ToAUserWhoAccepts_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ownerCtx := testutil.WithTestUser(context.Background(), f.ownerID)
	otherCtx := testutil.WithTestUser(context.Background(), f.otherID)
	nbID := f.pushOpenWords(t, ownerCtx, notebook.VisibilityPublic)
	other := usernameOf(t, f, f.otherID)

	resp, err := f.notebookHandler.TransferNotebook(ownerCtx, connect.NewRequest(&apiv1.TransferNotebookRequest{NotebookId: nbID, ToUsername: other}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.Transferred)
	assert.Equal(t, other, resp.Msg.ToUsername)
	assert.Equal(t, f.ownerID, ownerOf(t, f, nbID), "the owner keeps it until the request is accepted")

	// Both sides see the request.
	list, err := f.notebookHandler.ListNotebookTransfers(otherCtx, connect.NewRequest(&apiv1.ListNotebookTransfersRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Incoming, 1)
	assert.Equal(t, nbID, list.Msg.Incoming[0].NotebookId)
	assert.Equal(t, "Open Words (composite attribution demo)", list.Msg.Incoming[0].NotebookName)
	assert.Equal(t, usernameOf(t, f, f.ownerID), list.Msg.Incoming[0].FromUsername)
	assert.Empty(t, list.Msg.Outgoing)
	sent, err := f.notebookHandler.ListNotebookTransfers(ownerCtx, connect.NewRequest(&apiv1.ListNotebookTransfersRequest{}))
	require.NoError(t, err)
	require.Len(t, sent.Msg.Outgoing, 1)
	assert.Equal(t, other, sent.Msg.Outgoing[0].ToUsername)

	_, err = f.notebookHandler.RespondNotebookTransfer(otherCtx, connect.NewRequest(&apiv1.RespondNotebookTransferRequest{NotebookId: nbID, Accept: true}))
	require.NoError(t, err)

	assert.Equal(t, f.otherID, ownerOf(t, f, nbID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notebook_transfers`))
	// The new owner manages it; the old one no longer can.
	_, err = f.notebookHandler.SetNotebookVisibility(otherCtx, connect.NewRequest(&apiv1.SetNotebookVisibilityRequest{NotebookId: nbID, Visibility: notebook.VisibilityPrivate}))
	require.NoError(t, err)
	_, err = f.notebookHandler.SetNotebookVisibility(ownerCtx, connect.NewRequest(&apiv1.SetNotebookVisibilityRequest{NotebookId: nbID, Visibility: notebook.VisibilityPublic}))
	requireCode(t, err, connect.CodePermissionDenied, "NBV-101")
}

func TestTransferNotebook_DeclineAndCancelLeaveTheOwner_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ownerCtx := testutil.WithTestUser(context.Background(), f.ownerID)
	otherCtx := testutil.WithTestUser(context.Background(), f.otherID)
	nbID := f.pushOpenWords(t, ownerCtx, notebook.VisibilityPrivate)
	req := &apiv1.TransferNotebookRequest{NotebookId: nbID, ToUsername: usernameOf(t, f, f.otherID)}

	_, err := f.notebookHandler.TransferNotebook(ownerCtx, connect.NewRequest(req))
	require.NoError(t, err)
	_, err = f.notebookHandler.RespondNotebookTransfer(otherCtx, connect.NewRequest(&apiv1.RespondNotebookTransferRequest{NotebookId: nbID}))
	require.NoError(t, err)
	assert.Equal(t, f.ownerID, ownerOf(t, f, nbID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notebook_transfers`))

	_, err = f.notebookHandler.TransferNotebook(ownerCtx, connect.NewRequest(req))
	require.NoError(t, err)
	_, err = f.notebookHandler.CancelNotebookTransfer(ownerCtx, connect.NewRequest(&apiv1.CancelNotebookTransferRequest{NotebookId: nbID}))
	require.NoError(t, err)
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notebook_transfers`))

	// Nothing is pending any more: accepting or cancelling again says so.
	_, err = f.notebookHandler.RespondNotebookTransfer(otherCtx, connect.NewRequest(&apiv1.RespondNotebookTransferRequest{NotebookId: nbID, Accept: true}))
	requireCode(t, err, connect.CodeNotFound, "NBT-107")
	_, err = f.notebookHandler.CancelNotebookTransfer(ownerCtx, connect.NewRequest(&apiv1.CancelNotebookTransferRequest{NotebookId: nbID}))
	requireCode(t, err, connect.CodeNotFound, "NBT-107")
	assert.Equal(t, f.ownerID, ownerOf(t, f, nbID))
}

func TestTransferNotebook_ToTheAdminAtOnce_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ownerCtx := testutil.WithTestUser(context.Background(), f.ownerID)
	nbID := f.pushOpenWords(t, ownerCtx, notebook.VisibilityPublic)
	req := &apiv1.TransferNotebookRequest{NotebookId: nbID, ToAdmin: true}

	_, err := f.notebookHandler.TransferNotebook(ownerCtx, connect.NewRequest(req))
	requireCode(t, err, connect.CodeFailedPrecondition, "NBT-106")
	assert.Contains(t, err.Error(), "No account is the admin yet")

	adminID := seedAdmin(t, f)
	resp, err := f.notebookHandler.TransferNotebook(ownerCtx, connect.NewRequest(req))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Transferred)
	assert.Equal(t, adminID, ownerOf(t, f, nbID))
	var visibility string
	require.NoError(t, f.db.Get(&visibility, `SELECT visibility FROM notebooks WHERE notebook_id = $1`, nbID))
	assert.Equal(t, notebook.VisibilityPublic, visibility, "the visibility is kept")
}

func TestTransferNotebook_RefusesBadRequests_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ownerCtx := testutil.WithTestUser(context.Background(), f.ownerID)
	otherCtx := testutil.WithTestUser(context.Background(), f.otherID)
	nbID := f.pushOpenWords(t, ownerCtx, notebook.VisibilityPublic)
	transfer := func(ctx context.Context, req *apiv1.TransferNotebookRequest) error {
		_, err := f.notebookHandler.TransferNotebook(ctx, connect.NewRequest(req))
		return err
	}

	requireCode(t, transfer(otherCtx, &apiv1.TransferNotebookRequest{NotebookId: nbID, ToUsername: usernameOf(t, f, f.ownerID)}),
		connect.CodePermissionDenied, "NBT-101")
	requireCode(t, transfer(ownerCtx, &apiv1.TransferNotebookRequest{NotebookId: "nb_missing", ToUsername: usernameOf(t, f, f.otherID)}),
		connect.CodeNotFound, "NBT-102")
	requireCode(t, transfer(ownerCtx, &apiv1.TransferNotebookRequest{NotebookId: nbID}), connect.CodeInvalidArgument, "NBT-103")
	requireCode(t, transfer(ownerCtx, &apiv1.TransferNotebookRequest{NotebookId: nbID, ToUsername: "someone", ToAdmin: true}),
		connect.CodeInvalidArgument, "NBT-103")
	requireCode(t, transfer(ownerCtx, &apiv1.TransferNotebookRequest{NotebookId: nbID, ToUsername: "nobody-by-this-name"}),
		connect.CodeNotFound, "NBT-104")
	requireCode(t, transfer(ownerCtx, &apiv1.TransferNotebookRequest{NotebookId: nbID, ToUsername: usernameOf(t, f, f.ownerID)}),
		connect.CodeInvalidArgument, "NBT-105")
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notebook_transfers`))
	assert.Equal(t, f.ownerID, ownerOf(t, f, nbID))
}

func TestTransferNotebook_AStaleRequestCannotBeAccepted_LivePostgres_Integration(t *testing.T) {
	f := newSourcesFixture(t)
	ownerCtx := testutil.WithTestUser(context.Background(), f.ownerID)
	otherCtx := testutil.WithTestUser(context.Background(), f.otherID)
	nbID := f.pushOpenWords(t, ownerCtx, notebook.VisibilityPublic)
	_, err := f.notebookHandler.TransferNotebook(ownerCtx, connect.NewRequest(&apiv1.TransferNotebookRequest{NotebookId: nbID, ToUsername: usernameOf(t, f, f.otherID)}))
	require.NoError(t, err)
	// The owner changes by another way (an operator reassigns it).
	adminID := seedAdmin(t, f)
	_, err = f.db.Exec(`UPDATE notebooks SET owner_user_id = $2 WHERE notebook_id = $1`, nbID, adminID)
	require.NoError(t, err)

	_, err = f.notebookHandler.RespondNotebookTransfer(otherCtx, connect.NewRequest(&apiv1.RespondNotebookTransferRequest{NotebookId: nbID, Accept: true}))

	requireCode(t, err, connect.CodeFailedPrecondition, "NBT-108")
	assert.Equal(t, adminID, ownerOf(t, f, nbID))
	assert.Equal(t, 0, countRows(t, f, `SELECT count(*) FROM notebook_transfers`), "the stale request is dropped")
}
