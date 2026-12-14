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

type workspaceLister interface {
	ListWorkspaces(context.Context, *connect.Request[v1.ListWorkspacesRequest]) (*connect.Response[v1.ListWorkspacesResponse], error)
}

// workspaceID resolves --workspace (or the only workspace there is) to an id.
func (a *app) workspaceID(ctx context.Context) (int64, error) {
	ws, err := resolveWorkspace(ctx, a.clients().workspaces, a.workspaceRef())
	if err != nil {
		return 0, err
	}
	return ws.Id, nil
}

func resolveWorkspace(ctx context.Context, l workspaceLister, ref string) (*v1.Workspace, error) {
	res, err := l.ListWorkspaces(ctx, connect.NewRequest(&v1.ListWorkspacesRequest{}))
	if err != nil {
		return nil, err
	}
	return pickWorkspace(res.Msg.Workspaces, ref)
}

// pickWorkspace finds ref (an id or a slug) among the caller's workspaces; without ref, the only one.
func pickWorkspace(list []*v1.Workspace, ref string) (*v1.Workspace, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		switch len(list) {
		case 0:
			return nil, &Error{Code: ExitNotFound, Message: "you are not a member of any workspace (create one in the web UI)"}
		case 1:
			return list[0], nil
		}
		return nil, usageError("several workspaces; choose one with -w or %s:\n%s", envWorkspace, workspaceChoices(list))
	}
	for _, ws := range list {
		if ws.Slug == ref {
			return ws, nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for _, ws := range list {
			if ws.Id == id {
				return ws, nil
			}
		}
	}
	return nil, &Error{Code: ExitNotFound, Message: fmt.Sprintf("no workspace %q among yours:\n%s", ref, workspaceChoices(list))}
}

func workspaceChoices(list []*v1.Workspace) string {
	if len(list) == 0 {
		return "  (none)"
	}
	var b strings.Builder
	for _, ws := range list {
		fmt.Fprintf(&b, "  %d  %s  (%s)\n", ws.Id, ws.Slug, ws.Name)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (a *app) workspacesCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List your workspaces",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			res, err := a.clients().workspaces.ListWorkspaces(ctx, connect.NewRequest(&v1.ListWorkspacesRequest{}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "ID", "SLUG", "NAME", "ROLE")
			for _, ws := range res.Msg.Workspaces {
				t.row(strconv.FormatInt(ws.Id, 10), ws.Slug, ws.Name, enumName(ws.Role))
			}
			return t.flush()
		}),
	}
	return group("workspaces", "Workspaces you can use", []string{"ws"}, list)
}
