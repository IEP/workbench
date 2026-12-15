package client

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// notebookID resolves a notebook given by id or by exact title.
func (a *app) notebookID(ctx context.Context, ws int64, ref string) (int64, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		return id, nil
	}
	res, err := a.clients().notebooks.ListNotebooks(ctx, connect.NewRequest(&v1.ListNotebooksRequest{WorkspaceId: ws}))
	if err != nil {
		return 0, err
	}
	return pickNotebook(res.Msg.Notebooks, ref)
}

func pickNotebook(list []*v1.Notebook, title string) (int64, error) {
	var found []*v1.Notebook
	for _, nb := range list {
		if nb.Title == title {
			found = append(found, nb)
		}
	}
	switch len(found) {
	case 1:
		return found[0].Id, nil
	case 0:
		return 0, &Error{Code: ExitNotFound, Message: fmt.Sprintf("no notebook titled %q (see: %s)", title, cmdLine("notebooks list"))}
	}
	ids := make([]string, len(found))
	for i, nb := range found {
		ids[i] = strconv.FormatInt(nb.Id, 10)
	}
	return 0, usageError("several notebooks are titled %q (ids %s); use the id", title, strings.Join(ids, ", "))
}

// notebookArg resolves the workspace and the notebook named by the first argument.
func (a *app) notebookArg(ctx context.Context, ref string) (ws, nb int64, err error) {
	if ws, err = a.workspaceID(ctx); err != nil {
		return 0, 0, err
	}
	nb, err = a.notebookID(ctx, ws, ref)
	return ws, nb, err
}

func (a *app) getNotebook(ctx context.Context, ws, nb int64) (*v1.GetNotebookResponse, error) {
	res, err := a.clients().notebooks.GetNotebook(ctx, connect.NewRequest(&v1.GetNotebookRequest{WorkspaceId: ws, NotebookId: nb}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (a *app) notebooksCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List notebooks, grouped by folder",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.ListNotebooks(ctx, connect.NewRequest(&v1.ListNotebooksRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeNotebookTree(cmd.OutOrStdout(), res.Msg)
		}),
	}

	var markdown bool
	show := &cobra.Command{
		Use:   "show NOTEBOOK",
		Short: "Show a notebook's cells (ids, kinds, positions, content)",
		Long:  "Show a notebook's cells. NOTEBOOK is an id or an exact title. --markdown renders it as a document.",
		Example: "  workbench notebooks show 12\n" +
			"  workbench notebooks show 'Weekly revenue' --markdown",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.getNotebook(ctx, ws, nb)
			if err != nil {
				return err
			}
			switch {
			case a.json:
				return printJSON(cmd.OutOrStdout(), res)
			case markdown:
				_, err = io.WriteString(cmd.OutOrStdout(), renderMarkdown(res))
				return err
			}
			return writeNotebook(cmd.OutOrStdout(), res)
		}),
	}
	show.Flags().BoolVar(&markdown, "markdown", false, "render as markdown: notes as-is, SQL in ```sql blocks, charts described")

	var folder string
	create := &cobra.Command{
		Use:     "create [TITLE]",
		Short:   "Create a notebook",
		Example: "  workbench notebooks create 'Churn deep dive' --folder Retention",
		Args:    cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.CreateNotebookRequest{WorkspaceId: ws}
			if len(args) == 1 {
				req.Title = &args[0]
			}
			if folder != "" {
				fid, _, err := a.folderID(ctx, ws, folder)
				if err != nil {
					return err
				}
				req.FolderId = &fid
			}
			res, err := a.clients().notebooks.CreateNotebook(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "created notebook %d %q\n", res.Msg.Notebook.Id, res.Msg.Notebook.Title)
			return err
		}),
	}
	create.Flags().StringVar(&folder, "folder", "", "folder to put it in: id, path (Sales/2026) or unique name")

	rename := &cobra.Command{
		Use:   "rename NOTEBOOK TITLE",
		Short: "Rename a notebook",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			// Params stay unset: a set params message would replace every value.
			res, err := a.clients().notebooks.UpdateNotebook(ctx, connect.NewRequest(&v1.UpdateNotebookRequest{
				WorkspaceId: ws, NotebookId: nb, Title: &args[1],
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "renamed notebook %d to %q\n", nb, res.Msg.Notebook.Title)
			return err
		}),
	}

	del := &cobra.Command{
		Use:   "delete NOTEBOOK",
		Short: "Delete a notebook",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.DeleteNotebook(ctx, connect.NewRequest(&v1.DeleteNotebookRequest{WorkspaceId: ws, NotebookId: nb}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "deleted notebook %d\n", nb)
			return err
		}),
	}

	var toFolder string
	var top bool
	move := &cobra.Command{
		Use:   "move NOTEBOOK (--folder FOLDER | --top)",
		Short: "Move a notebook into a folder, or back to the top level",
		Example: "  workbench notebooks move 12 --folder Sales/2026\n" +
			"  workbench notebooks move 12 --top",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if (toFolder == "") == !top {
				return usageError("give either --folder FOLDER or --top")
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			req := &v1.MoveNotebookRequest{WorkspaceId: ws, NotebookId: nb}
			tree := newFolderTree(nil)
			if toFolder != "" {
				fid, t, err := a.folderID(ctx, ws, toFolder)
				if err != nil {
					return err
				}
				req.FolderId, tree = &fid, t
			}
			res, err := a.clients().notebooks.MoveNotebook(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "moved notebook %d to %s\n", nb, placeName(tree, req.FolderId))
			return err
		}),
	}
	move.Flags().StringVar(&toFolder, "folder", "", "folder: id, path (Sales/2026) or unique name")
	move.Flags().BoolVar(&top, "top", false, "move to the top level")

	return group("notebooks", "List, show, create and organize notebooks, and keep them as files", []string{"notebook", "nb"},
		list, show, create, rename, del, move, a.notebookPushCmd(), a.notebookPullCmd())
}

// writeNotebookTree lists the folder tree with each folder's notebooks, then the top-level notebooks.
func writeNotebookTree(w io.Writer, res *v1.ListNotebooksResponse) error {
	tree := newFolderTree(res.Folders)
	inFolder := map[int64][]*v1.Notebook{}
	var top []*v1.Notebook
	for _, nb := range res.Notebooks {
		if nb.FolderId != nil && tree.byID[*nb.FolderId] != nil {
			inFolder[*nb.FolderId] = append(inFolder[*nb.FolderId], nb)
		} else {
			top = append(top, nb)
		}
	}
	t := newTable(w, "ID", "TITLE", "UPDATED")
	tree.walk(func(f *v1.Folder, depth int) {
		pad := strings.Repeat("  ", depth)
		t.row("", fmt.Sprintf("%s%s/  (folder %d)", pad, f.Name, f.Id), "")
		for _, nb := range inFolder[f.Id] {
			t.row(strconv.FormatInt(nb.Id, 10), pad+"  "+nb.Title, fmtTime(nb.UpdatedAt))
		}
	})
	if len(res.Folders) > 0 && len(top) > 0 {
		t.row("", "(top level)", "")
	}
	for _, nb := range top {
		t.row(strconv.FormatInt(nb.Id, 10), nb.Title, fmtTime(nb.UpdatedAt))
	}
	return t.flush()
}

// writeNotebook prints a notebook's cells with what an editor needs to address them.
func writeNotebook(w io.Writer, res *v1.GetNotebookResponse) error {
	nb := res.Notebook
	fmt.Fprintf(w, "notebook %d: %s\n", nb.Id, nb.Title)
	if nb.FolderId != nil {
		fmt.Fprintf(w, "folder: %d\n", *nb.FolderId)
	}
	if len(nb.Params) > 0 {
		fmt.Fprintf(w, "params: %s\n", fmtParamValues(nb.Params))
	}
	if len(res.Cells) == 0 {
		fmt.Fprintln(w, "(no cells)")
	}
	for _, c := range res.Cells {
		head := fmt.Sprintf("--- cell %d  position %d  %s", c.Id, c.Position, enumName(c.Kind))
		if c.Name != nil && *c.Name != "" {
			head += "  name " + *c.Name
		}
		if c.AnalysisId != nil {
			head += fmt.Sprintf("  analysis %d", *c.AnalysisId)
		}
		fmt.Fprintln(w, head)
		if c.Kind == v1.CellKind_CELL_KIND_CHART {
			fmt.Fprintln(w, describeChart(c, res.Cells))
			continue
		}
		if c.Content != "" {
			fmt.Fprintln(w, strings.TrimRight(c.Content, "\n"))
		}
	}
	return nil
}

func fmtParamValues(params map[string]string) string {
	names := sortedKeys(params)
	for i, n := range names {
		names[i] = n + "=" + strconv.Quote(params[n])
	}
	return strings.Join(names, " ")
}

// indexOf is the index of the cell with this id, or -1.
func indexOf(cells []*v1.Cell, id int64) int {
	return slices.IndexFunc(cells, func(c *v1.Cell) bool { return c.Id == id })
}
