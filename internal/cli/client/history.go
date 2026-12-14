package client

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func (a *app) historyCmd() *cobra.Command {
	var limit int32
	list := &cobra.Command{
		Use:   "list NOTEBOOK",
		Short: "Saved cell states, newest first (each is the state before an edit or delete)",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			req := &v1.GetHistoryRequest{WorkspaceId: ws, NotebookId: nb, Limit: &limit}
			res, err := a.clients().notebooks.GetHistory(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "REVISION", "CELL", "REPLACED BY", "KIND", "POSITION", "AUTHOR", "SAVED", "CONTENT")
			for _, r := range res.Msg.Revisions {
				cell := strconv.FormatInt(r.CellId, 10)
				if !r.CellExists {
					cell += " (deleted)"
				}
				t.row(strconv.FormatInt(r.Id, 10), cell, r.Action, enumName(r.Kind), strconv.Itoa(int(r.Position)),
					fmtOptStr(r.Author), fmtTime(r.CreatedAt), truncate(firstLine(r.Content), 60))
			}
			return t.flush()
		}),
	}
	list.Flags().Int32VarP(&limit, "limit", "n", 20, "revisions to show (1–500)")

	restore := &cobra.Command{
		Use:   "restore NOTEBOOK REVISION",
		Short: "Put a saved state back into its cell (or re-add a deleted cell); the current state is saved first",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			rev, err := parseID("revision", args[1])
			if err != nil {
				return err
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.RestoreRevision(ctx, connect.NewRequest(&v1.RestoreRevisionRequest{WorkspaceId: ws, NotebookId: nb, RevisionId: rev}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "restored revision %d into cell %d\n", rev, res.Msg.Cell.Id)
			return err
		}),
	}
	return group("history", "A notebook's cell history: list and restore revisions", nil, list, restore)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " …"
	}
	return s
}
