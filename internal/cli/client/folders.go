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

const folderRefHelp = "FOLDER is an id, a path from the top (Sales/2026) or a name only one folder has."

func (a *app) foldersCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "Show the folder tree with paths and notebook counts",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, tree, err := a.folders(ctx, ws)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), &v1.ListNotebooksResponse{Folders: res.Folders})
			}
			count := map[int64]int{}
			for _, nb := range res.Notebooks {
				if nb.FolderId != nil {
					count[*nb.FolderId]++
				}
			}
			t := newTable(cmd.OutOrStdout(), "ID", "FOLDER", "PATH", "NOTEBOOKS")
			tree.walk(func(f *v1.Folder, depth int) {
				t.row(strconv.FormatInt(f.Id, 10), strings.Repeat("  ", depth)+f.Name, tree.path(f.Id), strconv.Itoa(count[f.Id]))
			})
			return t.flush()
		}),
	}

	var parent string
	create := &cobra.Command{
		Use:   "create NAME [--parent FOLDER]",
		Short: "Create a folder, at the top level or inside --parent",
		Long:  "Create a folder. Names are unique among siblings (ignoring case). " + folderRefHelp,
		Example: "  workbench folders create Sales\n" +
			"  workbench folders create 2026 --parent Sales",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.CreateFolderRequest{WorkspaceId: ws, Name: args[0]}
			tree := newFolderTree(nil)
			if parent != "" {
				pid, t, err := a.folderID(ctx, ws, parent)
				if err != nil {
					return err
				}
				req.ParentId, tree = &pid, t
			}
			res, err := a.clients().notebooks.CreateFolder(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "created folder %d %q in %s\n", res.Msg.Folder.Id, res.Msg.Folder.Name, placeName(tree, req.ParentId))
			return err
		}),
	}
	create.Flags().StringVar(&parent, "parent", "", "folder to create it in (default: the top level)")

	rename := &cobra.Command{
		Use:   "rename FOLDER NAME",
		Short: "Rename a folder",
		Long:  "Rename a folder. " + folderRefHelp,
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			fid, _, err := a.folderID(ctx, ws, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.RenameFolder(ctx, connect.NewRequest(&v1.RenameFolderRequest{WorkspaceId: ws, FolderId: fid, Name: args[1]}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "renamed folder %d to %q\n", fid, res.Msg.Folder.Name)
			return err
		}),
	}

	var to string
	var top bool
	move := &cobra.Command{
		Use:   "move FOLDER (--parent FOLDER | --top)",
		Short: "Move a folder, with everything in it, into another folder or to the top level",
		Long:  "Move a folder with its notebooks and subfolders. A folder can't go inside itself. " + folderRefHelp,
		Example: "  workbench folders move 2026 --parent Archive\n" +
			"  workbench folders move Archive/2026 --top",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if (to == "") == !top {
				return usageError("give either --parent FOLDER or --top")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			fid, tree, err := a.folderID(ctx, ws, args[0])
			if err != nil {
				return err
			}
			req := &v1.MoveFolderRequest{WorkspaceId: ws, FolderId: fid}
			if to != "" {
				pid, err := tree.resolve(to)
				if err != nil {
					return err
				}
				req.ParentId = &pid
			}
			res, err := a.clients().notebooks.MoveFolder(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "moved folder %d to %s\n", fid, placeName(tree, req.ParentId))
			return err
		}),
	}
	move.Flags().StringVar(&to, "parent", "", "folder to move it into")
	move.Flags().BoolVar(&top, "top", false, "move to the top level")

	del := &cobra.Command{
		Use:   "delete FOLDER",
		Short: "Delete a folder; its notebooks and subfolders move up to its parent",
		Long:  "Delete a folder; its notebooks and subfolders move up to its parent. " + folderRefHelp,
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			fid, tree, err := a.folderID(ctx, ws, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.DeleteFolder(ctx, connect.NewRequest(&v1.DeleteFolderRequest{WorkspaceId: ws, FolderId: fid}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			var parent *int64
			if p := tree.parent(tree.byID[fid]); p != 0 {
				parent = &p
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "deleted folder %d; its contents moved up to %s\n", fid, placeName(tree, parent))
			return err
		}),
	}

	return group("folders", "Nested notebook folders", []string{"folder"}, list, create, rename, move, del)
}
