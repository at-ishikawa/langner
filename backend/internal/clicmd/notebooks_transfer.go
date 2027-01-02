package clicmd

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
)

// The `langner notebooks` commands that hand a notebook to a new owner, list
// pending transfers, and answer or withdraw them.

func newNotebooksTransferCommand() *cobra.Command {
	var server string
	var toAdmin bool
	cmd := &cobra.Command{
		Use:   "transfer <nb_id> [<username>] [--admin]",
		Short: "Hand one of your notebooks to another user or to the admin",
		Long: `Hand a notebook you own to a new owner.

With a username, that user is asked to accept it (in the web app's Settings, or
with 'langner notebooks accept-transfer'); you stay the owner until they do, and
can withdraw it with 'langner notebooks cancel-transfer'. A new request for the
same notebook replaces the old one. With --admin, the admin account takes it at
once.

The new owner can push updates, change its visibility or delete it; you can no
longer. Your learning history on it stays yours. Find the id with
'langner notebooks list' (the NOTEBOOK ID column).`,
		Args: func(cmd *cobra.Command, args []string) error {
			if toAdmin && len(args) != 1 {
				return fmt.Errorf("give a notebook id and --admin, not a username as well")
			}
			if !toAdmin && len(args) != 2 {
				return fmt.Errorf("give a notebook id and a username, or a notebook id and --admin")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			req := &apiv1.TransferNotebookRequest{NotebookId: args[0], ToAdmin: toAdmin}
			if !toAdmin {
				req.ToUsername = args[1]
			}
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			client := newNotebookClient(store, store.ResolveServer(server))
			resp, err := client.TransferNotebook(cmd.Context(), connect.NewRequest(req))
			if err != nil {
				return fmt.Errorf("transfer notebook: %w", err)
			}
			if resp.Msg.Transferred {
				fmt.Printf("Notebook %s now belongs to the admin (%s)\n", resp.Msg.NotebookId, resp.Msg.ToUsername)
			} else {
				fmt.Printf("Asked %s to accept notebook %s; you own it until they do\n", resp.Msg.ToUsername, resp.Msg.NotebookId)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&toAdmin, "admin", false, "hand the notebook to the admin account at once")
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	return cmd
}

func newNotebooksTransfersCommand() *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "transfers",
		Short: "List pending notebook transfers you received or sent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			client := newNotebookClient(store, store.ResolveServer(server))
			resp, err := client.ListNotebookTransfers(cmd.Context(), connect.NewRequest(&apiv1.ListNotebookTransfersRequest{}))
			if err != nil {
				return fmt.Errorf("list notebook transfers: %w", err)
			}
			if len(resp.Msg.Incoming)+len(resp.Msg.Outgoing) == 0 {
				fmt.Println("No pending notebook transfers.")
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "DIRECTION\tNOTEBOOK ID\tNAME\tFROM\tTO")
			for _, t := range resp.Msg.Incoming {
				_, _ = fmt.Fprintf(tw, "received\t%s\t%s\t%s\t%s\n", t.NotebookId, t.NotebookName, t.FromUsername, t.ToUsername)
			}
			for _, t := range resp.Msg.Outgoing {
				_, _ = fmt.Fprintf(tw, "sent\t%s\t%s\t%s\t%s\n", t.NotebookId, t.NotebookName, t.FromUsername, t.ToUsername)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	return cmd
}

// newNotebooksRespondCommand builds accept-transfer (accept) or
// decline-transfer.
func newNotebooksRespondCommand(accept bool) *cobra.Command {
	var server string
	verb, past := "decline", "Declined"
	if accept {
		verb, past = "accept", "You now own"
	}
	cmd := &cobra.Command{
		Use:   verb + "-transfer <nb_id>",
		Short: strings.ToUpper(verb[:1]) + verb[1:] + " a notebook someone asked you to take over",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			client := newNotebookClient(store, store.ResolveServer(server))
			resp, err := client.RespondNotebookTransfer(cmd.Context(), connect.NewRequest(&apiv1.RespondNotebookTransferRequest{
				NotebookId: args[0], Accept: accept,
			}))
			if err != nil {
				return fmt.Errorf("%s transfer: %w", verb, err)
			}
			fmt.Printf("%s notebook %s\n", past, resp.Msg.NotebookId)
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	return cmd
}

func newNotebooksCancelTransferCommand() *cobra.Command {
	var server string
	cmd := &cobra.Command{
		Use:   "cancel-transfer <nb_id>",
		Short: "Withdraw a notebook transfer you sent",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := LoadCredentials()
			if err != nil {
				return err
			}
			client := newNotebookClient(store, store.ResolveServer(server))
			resp, err := client.CancelNotebookTransfer(cmd.Context(), connect.NewRequest(&apiv1.CancelNotebookTransferRequest{
				NotebookId: args[0],
			}))
			if err != nil {
				return fmt.Errorf("cancel transfer: %w", err)
			}
			fmt.Printf("Withdrew the transfer of notebook %s\n", resp.Msg.NotebookId)
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "server base URL")
	return cmd
}
