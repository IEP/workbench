package client

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func parseID(what, s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, usageError("bad %s id %q: want a number", what, s)
	}
	return id, nil
}

func parseCellKind(s string) (v1.CellKind, error) {
	switch s {
	case "sql":
		return v1.CellKind_CELL_KIND_SQL, nil
	case "markdown", "md", "note":
		return v1.CellKind_CELL_KIND_MARKDOWN, nil
	}
	return 0, usageError("--kind must be sql or markdown (charts: %s)", cmdLine("charts create"))
}

func (a *app) cellsCmd() *cobra.Command {
	return group("cells", "Add, edit, move, delete and run notebook cells", []string{"cell"},
		a.cellAddCmd(), a.cellNoteCmd(), a.cellUpdateCmd(), a.cellDeleteCmd(), a.cellMoveCmd(), a.cellRunCmd(), a.cellReadsCmd(), a.cellConflictsCmd())
}

func (a *app) cellAddCmd() *cobra.Command {
	var kind, file string
	var position int32
	cmd := &cobra.Command{
		Use:   "add NOTEBOOK [CONTENT | -]",
		Short: "Add a SQL or markdown cell (last, or at --position)",
		Example: "  workbench cells add 12 'SELECT country, count(*) AS orders FROM orders GROUP BY country'\n" +
			"  workbench cells add 12 --kind markdown --file notes.md --position 0\n" +
			"  cat query.sql | workbench cells add 12 -",
		Args: cobra.MinimumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			k, err := parseCellKind(kind)
			if err != nil {
				return err
			}
			content, err := readText(cmd, args[1:], file)
			if err != nil {
				return err
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			req := &v1.AddCellRequest{WorkspaceId: ws, NotebookId: nb, Kind: k, Content: &content}
			if cmd.Flags().Changed("position") {
				req.Position = &position
			}
			return a.addCell(ctx, cmd, req)
		}),
	}
	cmd.Flags().StringVarP(&kind, "kind", "k", "sql", "sql or markdown")
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the content from a file (- for stdin)")
	cmd.Flags().Int32Var(&position, "position", 0, "0-based position (default: last)")
	return cmd
}

func (a *app) cellNoteCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:     "note NOTEBOOK [TEXT | -]",
		Short:   "Add a markdown note at the end of a notebook",
		Example: "  workbench cells note 12 'Revenue dipped in March because of the outage on 2026-03-14.'",
		Args:    cobra.MinimumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			content, err := readText(cmd, args[1:], file)
			if err != nil {
				return err
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			return a.addCell(ctx, cmd, &v1.AddCellRequest{WorkspaceId: ws, NotebookId: nb, Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: &content})
		}),
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the text from a file (- for stdin)")
	return cmd
}

func (a *app) addCell(ctx context.Context, cmd *cobra.Command, req *v1.AddCellRequest) error {
	res, err := a.clients().notebooks.AddCell(ctx, connect.NewRequest(req))
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(cmd.OutOrStdout(), res.Msg)
	}
	c := res.Msg.Cell
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "added %s cell %d at position %d\n", enumName(c.Kind), c.Id, c.Position)
	return err
}

func (a *app) cellUpdateCmd() *cobra.Command {
	var file, name string
	cmd := &cobra.Command{
		Use:   "update NOTEBOOK CELL [CONTENT | -]",
		Short: "Replace a cell's content (and/or its --name); the old state stays in the history",
		Example: "  workbench cells update 12 41 'SELECT country, sum(total) AS revenue FROM orders GROUP BY country'\n" +
			"  workbench cells update 12 41 --file query.sql\n" +
			"  workbench cells update 12 41 --name revenue_by_country",
		Args: cobra.MinimumNArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			cell, err := parseID("cell", args[1])
			if err != nil {
				return err
			}
			req := &v1.UpdateCellRequest{CellId: cell}
			if len(args) > 2 || file != "" || !cmd.Flags().Changed("name") {
				content, err := readText(cmd, args[2:], file)
				if err != nil {
					return err
				}
				req.Content = &content
			}
			if cmd.Flags().Changed("name") {
				req.Name = &name
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			req.WorkspaceId, req.NotebookId = ws, nb
			res, err := a.clients().notebooks.UpdateCell(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "updated cell %d\n", res.Msg.Cell.Id)
			return err
		}),
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the content from a file (- for stdin)")
	cmd.Flags().StringVar(&name, "name", "", "set the cell's name")
	return cmd
}

func (a *app) cellDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete NOTEBOOK CELL",
		Short: "Delete a cell (restorable from the history)",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			cell, err := parseID("cell", args[1])
			if err != nil {
				return err
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.DeleteCell(ctx, connect.NewRequest(&v1.DeleteCellRequest{WorkspaceId: ws, NotebookId: nb, CellId: cell}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "deleted cell %d (undo: %s %d, then history restore)\n", cell, cmdLine("history list"), nb)
			return err
		}),
	}
}

func (a *app) cellMoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "move NOTEBOOK CELL POSITION",
		Short:   "Move a cell to a 0-based position (past the end means last)",
		Example: "  workbench cells move 12 41 0",
		Args:    cobra.ExactArgs(3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			cell, err := parseID("cell", args[1])
			if err != nil {
				return err
			}
			pos, err := strconv.ParseInt(args[2], 10, 32)
			if err != nil || pos < 0 {
				return usageError("bad position %q: want a number from 0", args[2])
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.MoveCell(ctx, connect.NewRequest(&v1.MoveCellRequest{
				WorkspaceId: ws, NotebookId: nb, CellId: cell, Position: int32(pos),
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "POSITION", "CELL", "KIND")
			for _, c := range res.Msg.Cells {
				t.row(strconv.Itoa(int(c.Position)), strconv.FormatInt(c.Id, 10), enumName(c.Kind))
			}
			return t.flush()
		}),
	}
}

func (a *app) cellRunCmd() *cobra.Command {
	var limit int64
	cmd := &cobra.Command{
		Use:   "run NOTEBOOK CELL",
		Short: "Run a SQL cell with the notebook's parameters",
		Example: "  workbench cells run 12 41\n" +
			"  workbench cells run 12 41 --limit 500 --json",
		Args: cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			cell, err := parseID("cell", args[1])
			if err != nil {
				return err
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.getNotebook(ctx, ws, nb)
			if err != nil {
				return err
			}
			req, err := cellQuery(res, cell)
			if err != nil {
				return err
			}
			req.WorkspaceId = ws
			return a.runQueryShowing(ctx, cmd, req, uiCellRows, limit)
		}),
	}
	cmd.Flags().Int64VarP(&limit, "limit", "n", defaultLimit, "rows to return (at most 500 unless --json)")
	return cmd
}

// cellQuery is the query a SQL cell runs: its SQL with the notebook's parameter values.
func cellQuery(nb *v1.GetNotebookResponse, cellID int64) (*v1.RunQueryRequest, error) {
	i := indexOf(nb.Cells, cellID)
	if i < 0 {
		return nil, &Error{Code: ExitNotFound, Message: fmt.Sprintf("notebook %d has no cell %d", nb.Notebook.Id, cellID)}
	}
	c := nb.Cells[i]
	if c.Kind != v1.CellKind_CELL_KIND_SQL {
		return nil, usageError("cell %d is a %s cell, not SQL", cellID, enumName(c.Kind))
	}
	id := c.Id
	return &v1.RunQueryRequest{Sql: c.Content, CellId: &id, Params: nb.Notebook.Params}, nil
}

func (a *app) cellReadsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reads NOTEBOOK",
		Short: "Which SQL cells each SQL cell reads by name (FROM revenue_by_region)",
		Long: "A SQL cell can read a SQL cell above it as a table, by the cell's name or key when that is a plain\n" +
			"identifier (any case). Running the cell runs those cells too, as CTEs of one statement. A table\n" +
			"(or view) wins over a cell of the same name: the cell reads the table and gets a warning; rename\n" +
			"the cell to read it (see: workbench cells conflicts).",
		Example: "  workbench cells reads 12\n" +
			"  workbench cells reads 12 --json",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.GetCellDependencies(ctx, connect.NewRequest(&v1.GetCellDependenciesRequest{WorkspaceId: ws, NotebookId: nb}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "CELL", "READS")
			for _, c := range res.Msg.Cells {
				var reads []string
				for _, r := range c.Reads {
					reads = append(reads, fmt.Sprintf("%s (cell %d)", r.Name, r.CellId))
				}
				if c.Error != nil {
					reads = append(reads, "error: "+c.GetError())
				}
				for _, w := range c.Warnings {
					reads = append(reads, "warning: "+w)
				}
				if len(reads) == 0 {
					reads = []string{"-"}
				}
				t.row(strconv.FormatInt(c.CellId, 10), printable(strings.Join(reads, ", ")))
			}
			return t.flush()
		}),
	}
}

// cellConflict is a SQL cell whose name a table has too, for cells conflicts.
type cellConflict struct {
	NotebookID    int64   `json:"notebookId"`
	NotebookTitle string  `json:"notebookTitle"`
	CellID        int64   `json:"cellId"`
	Position      int32   `json:"position"`
	CellName      string  `json:"cellName,omitempty"`
	Name          string  `json:"name"`
	Kind          string  `json:"kind"`
	ReadBy        []int64 `json:"readBy"`
}

func (a *app) cellConflictsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "conflicts [NOTEBOOK]",
		Short: "SQL cells named like a table: cells below read the table, not the cell",
		Long: "A table (or view) wins over a SQL cell of the same name: a cell below that reads the name reads\n" +
			"the table, as before cells could be read, and gets a warning. Lists each SQL cell whose name or\n" +
			"key a table has too, in one notebook or in every notebook of the workspace, with the cells below\n" +
			"that read the name (READ BY: they read the table). Rename the cell to read it. Exits 0 either way.",
		Example: "  workbench cells conflicts\n" +
			"  workbench cells conflicts 12 --json",
		Args: cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.ListNotebooks(ctx, connect.NewRequest(&v1.ListNotebooksRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			notebooks := res.Msg.Notebooks
			if len(args) == 1 {
				id, err := a.notebookID(ctx, ws, args[0])
				if err != nil {
					return err
				}
				notebooks = slices.DeleteFunc(notebooks, func(nb *v1.Notebook) bool { return nb.Id != id })
				if len(notebooks) == 0 {
					notebooks = []*v1.Notebook{{Id: id}}
				}
			}
			out := []cellConflict{}
			for _, nb := range notebooks {
				found, err := a.notebookConflicts(ctx, ws, nb)
				if err != nil {
					return err
				}
				out = append(out, found...)
			}
			if a.json {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(out)
			}
			if len(out) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no SQL cell is named like a table")
				return nil
			}
			t := newTable(cmd.OutOrStdout(), "NOTEBOOK", "CELL", "POSITION", "NAME", "IS A", "READ BY")
			for _, c := range out {
				readBy := "-"
				if len(c.ReadBy) > 0 {
					ids := make([]string, len(c.ReadBy))
					for i, id := range c.ReadBy {
						ids[i] = strconv.FormatInt(id, 10)
					}
					readBy = "cells " + strings.Join(ids, ", ")
				}
				t.row(printable(fmt.Sprintf("%d %s", c.NotebookID, c.NotebookTitle)), strconv.FormatInt(c.CellID, 10),
					strconv.Itoa(int(c.Position)), c.Name, c.Kind, readBy)
			}
			return t.flush()
		}),
	}
}

// notebookConflicts are nb's SQL cells named like a table, by position.
func (a *app) notebookConflicts(ctx context.Context, ws int64, nb *v1.Notebook) ([]cellConflict, error) {
	res, err := a.clients().notebooks.GetCellDependencies(ctx, connect.NewRequest(&v1.GetCellDependenciesRequest{WorkspaceId: ws, NotebookId: nb.Id}))
	if err != nil {
		return nil, err
	}
	var out []cellConflict
	var cells *v1.GetNotebookResponse
	for _, d := range res.Msg.Cells {
		for _, c := range d.Conflicts {
			if cells == nil {
				if cells, err = a.getNotebook(ctx, ws, nb.Id); err != nil {
					return nil, err
				}
			}
			cc := cellConflict{
				NotebookID: nb.Id, NotebookTitle: cells.GetNotebook().GetTitle(), CellID: d.CellId,
				Name: c.Name, Kind: c.Kind, ReadBy: c.ReadBy,
			}
			if cc.ReadBy == nil {
				cc.ReadBy = []int64{}
			}
			if i := indexOf(cells.Cells, d.CellId); i >= 0 {
				cc.Position, cc.CellName = cells.Cells[i].Position, cells.Cells[i].GetName()
			}
			out = append(out, cc)
		}
	}
	return out, nil
}
