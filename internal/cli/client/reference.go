package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// referenceCmds edit reference tables: small tables maintained by hand, cell by cell, with a history.
func (a *app) referenceCmds() []*cobra.Command {
	var off bool
	editable := &cobra.Command{
		Use:   "editable TABLE [--off]",
		Short: "Make a plain table editable cell by cell (a reference table), or stop editing it",
		Long: "Make a plain table of at most 10,000 rows editable cell by cell: its rows get a key in the\n" +
			"_row_id column, and every edit is kept in its history. While editable it can't be refreshed,\n" +
			"scheduled or replaced by an import, which would drop the edits. --off makes it a plain table\n" +
			"again: the _row_id column and the history go.",
		Example: "  workbench tables editable region_targets\n" +
			"  workbench tables editable region_targets --off",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.SetTableEditable(ctx, connect.NewRequest(&v1.SetTableEditableRequest{
				WorkspaceId: ws, Name: args[0], Editable: !off,
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			msg := res.Msg.Table.GetName() + " is editable"
			if off {
				msg = res.Msg.Table.GetName() + " is a plain table again"
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), printable(msg))
			return err
		}),
	}
	editable.Flags().BoolVar(&off, "off", false, "stop editing: drop the row keys and the history")

	create := &cobra.Command{
		Use:   "create NAME COLUMN[:TYPE]...",
		Short: "Create an empty reference table with the given columns",
		Long: "Create an empty reference table, editable cell by cell. Types: VARCHAR (the default), BIGINT,\n" +
			"DOUBLE, DECIMAL(38,10), BOOLEAN, DATE, TIMESTAMP.",
		Example: "  workbench tables create country_aliases alias code\n" +
			"  workbench tables create region_targets region target:DOUBLE",
		Args: cobra.MinimumNArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.CreateReferenceTableRequest{Name: args[0]}
			for _, c := range args[1:] {
				name, typ, _ := strings.Cut(c, ":")
				req.Columns = append(req.Columns, &v1.ReferenceColumn{Name: name, Type: typ})
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req.WorkspaceId = ws
			res, err := a.clients().catalog.CreateReferenceTable(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "created "+printable(res.Msg.Table.GetName()))
			return err
		}),
	}

	rows := &cobra.Command{
		Use:     "rows TABLE",
		Short:   "Show a reference table's rows with their keys (KEY is what set and remove-rows take)",
		Example: "  workbench tables rows region_targets",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			res, err := a.referenceRows(ctx, args[0])
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res)
			}
			header := []string{"KEY"}
			for _, c := range res.Columns {
				header = append(header, c.Name)
			}
			t := newTable(cmd.OutOrStdout(), header...)
			for _, r := range res.Rows {
				cells := []string{strconv.FormatInt(r.Key, 10)}
				for _, v := range r.Values {
					if v.Value == nil {
						cells = append(cells, "NULL")
					} else {
						cells = append(cells, *v.Value)
					}
				}
				t.row(cells...)
			}
			return t.flush()
		}),
	}

	var setNull, expectNull bool
	var expect string
	set := &cobra.Command{
		Use:   "set TABLE KEY COLUMN (VALUE | --null) [--expect OLD | --expect-null]",
		Short: "Set one cell of a reference table",
		Long: "Set one cell of a reference table, found by its row's KEY (tables rows shows them). With --expect\n" +
			"the change is refused if the cell no longer holds OLD, so a concurrent edit is never overwritten;\n" +
			"without it the cell's current value is read first. An empty VALUE is NULL except in text columns.",
		Example: "  workbench tables set region_targets 3 target 12.5\n" +
			"  workbench tables set region_targets 3 target 13 --expect 12.5",
		Args: cobra.RangeArgs(3, 4),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			key, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return usageError("KEY must be a row key (a number): %s", args[1])
			}
			op := &v1.ReferenceSet{Key: key, Column: args[2]}
			switch {
			case setNull && len(args) == 4:
				return usageError("give either VALUE or --null")
			case !setNull && len(args) == 3:
				return usageError("give the VALUE, or --null")
			case !setNull:
				op.NewValue = &args[3]
			}
			switch {
			case expectNull && cmd.Flags().Changed("expect"):
				return usageError("give either --expect or --expect-null")
			case cmd.Flags().Changed("expect"):
				op.OldValue = &expect
			case !expectNull:
				if op.OldValue, err = a.currentValue(ctx, args[0], key, args[2]); err != nil {
					return err
				}
			}
			return a.editReference(ctx, cmd, args[0], &v1.ReferenceOp{Op: &v1.ReferenceOp_Set{Set: op}})
		}),
	}
	set.Flags().BoolVar(&setNull, "null", false, "set the cell to NULL")
	set.Flags().StringVar(&expect, "expect", "", "the value the cell must still hold")
	set.Flags().BoolVar(&expectNull, "expect-null", false, "the cell must still be NULL")

	addRow := &cobra.Command{
		Use:     "add-row TABLE COLUMN=VALUE...",
		Short:   "Add a row to a reference table; columns left out are NULL",
		Example: "  workbench tables add-row country_aliases alias=UK code=GBR",
		Args:    cobra.MinimumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			values := map[string]*v1.ReferenceValue{}
			for _, kv := range args[1:] {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return usageError("give values as COLUMN=VALUE: %s", kv)
				}
				values[k] = &v1.ReferenceValue{Value: &v}
			}
			return a.editReference(ctx, cmd, args[0], &v1.ReferenceOp{Op: &v1.ReferenceOp_Insert{Insert: &v1.ReferenceInsert{Values: values}}})
		}),
	}

	removeRows := &cobra.Command{
		Use:     "remove-rows TABLE KEY...",
		Short:   "Remove rows of a reference table by key (kept in its history, so revert puts them back)",
		Example: "  workbench tables remove-rows country_aliases 4 7",
		Args:    cobra.MinimumNArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			var ops []*v1.ReferenceOp
			for _, k := range args[1:] {
				key, err := strconv.ParseInt(k, 10, 64)
				if err != nil {
					return usageError("KEY must be a row key (a number): %s", k)
				}
				ops = append(ops, &v1.ReferenceOp{Op: &v1.ReferenceOp_Delete{Delete: &v1.ReferenceDelete{Key: key}}})
			}
			return a.editReference(ctx, cmd, args[0], ops...)
		}),
	}

	addColumn := &cobra.Command{
		Use:     "add-column TABLE NAME [TYPE]",
		Short:   "Add a column (NULL in every row) to a reference table; TYPE defaults to VARCHAR",
		Example: "  workbench tables add-column region_targets owner\n  workbench tables add-column region_targets weight DOUBLE",
		Args:    cobra.RangeArgs(2, 3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			col := &v1.ReferenceColumn{Name: args[1]}
			if len(args) == 3 {
				col.Type = args[2]
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.AddReferenceColumn(ctx, connect.NewRequest(&v1.AddReferenceColumnRequest{WorkspaceId: ws, Name: args[0], Column: col}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "added %s to %s\n", printable(args[1]), printable(res.Msg.Table.GetName()))
			return err
		}),
	}

	var limit int32
	history := &cobra.Command{
		Use:     "history TABLE [--limit N]",
		Short:   "Show a reference table's edits, latest first: who changed which cell or row, when",
		Example: "  workbench tables history region_targets",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.ListReferenceEdits(ctx, connect.NewRequest(&v1.ListReferenceEditsRequest{WorkspaceId: ws, Name: args[0], Limit: limit}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeEdits(cmd.OutOrStdout(), res.Msg.Edits)
		}),
	}
	history.Flags().Int32Var(&limit, "limit", 0, "most edits shown (default 100, at most 1000)")

	revert := &cobra.Command{
		Use:     "revert TABLE EDIT_ID",
		Short:   "Undo one edit of a reference table (refused if the cell or row changed since)",
		Example: "  workbench tables revert region_targets 42",
		Args:    cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return usageError("EDIT_ID must be a number (tables history shows them): %s", args[1])
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.RevertReferenceEdit(ctx, connect.NewRequest(&v1.RevertReferenceEditRequest{WorkspaceId: ws, Name: args[0], EditId: id}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			if err := opErrors(res.Msg.Errors); err != nil {
				return err
			}
			return writeEdits(cmd.OutOrStdout(), res.Msg.Edits)
		}),
	}

	return []*cobra.Command{editable, create, rows, set, addRow, removeRows, addColumn, history, revert}
}

func (a *app) referenceRows(ctx context.Context, table string) (*v1.GetReferenceRowsResponse, error) {
	ws, err := a.workspaceID(ctx)
	if err != nil {
		return nil, err
	}
	res, err := a.clients().catalog.GetReferenceRows(ctx, connect.NewRequest(&v1.GetReferenceRowsRequest{WorkspaceId: ws, Name: table}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// currentValue is a cell's value now, for a set given no --expect.
func (a *app) currentValue(ctx context.Context, table string, key int64, column string) (*string, error) {
	res, err := a.referenceRows(ctx, table)
	if err != nil {
		return nil, err
	}
	col := -1
	for i, c := range res.Columns {
		if strings.EqualFold(c.Name, column) {
			col = i
		}
	}
	if col < 0 {
		return nil, fmt.Errorf("%s has no column %s", table, column)
	}
	for _, r := range res.Rows {
		if r.Key == key {
			return r.Values[col].Value, nil
		}
	}
	return nil, fmt.Errorf("%s has no row %d (tables rows shows the keys)", table, key)
}

func (a *app) editReference(ctx context.Context, cmd *cobra.Command, table string, ops ...*v1.ReferenceOp) error {
	ws, err := a.workspaceID(ctx)
	if err != nil {
		return err
	}
	res, err := a.clients().catalog.EditReferenceTable(ctx, connect.NewRequest(&v1.EditReferenceTableRequest{WorkspaceId: ws, Name: table, Ops: ops}))
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(cmd.OutOrStdout(), res.Msg)
	}
	if err := opErrors(res.Msg.Errors); err != nil {
		return err
	}
	return writeEdits(cmd.OutOrStdout(), res.Msg.Edits)
}

// opErrors is the refused changes as one error; nothing was changed.
func opErrors(errs []*v1.ReferenceOpError) error {
	if len(errs) == 0 {
		return nil
	}
	lines := []string{"nothing was changed:"}
	for _, e := range errs {
		where := ""
		if e.Column != "" {
			where = e.Column + ": "
		}
		lines = append(lines, "  "+where+e.Message)
	}
	return errors.New(strings.Join(lines, "\n"))
}

func writeEdits(w io.Writer, edits []*v1.ReferenceEdit) error {
	if len(edits) == 0 {
		_, err := fmt.Fprintln(w, "no changes")
		return err
	}
	t := newTable(w, "ID", "WHEN", "WHO", "CHANGE")
	for _, e := range edits {
		t.row(strconv.FormatInt(e.Id, 10), fmtTime(e.EditedAt), orDash(e.GetAuthor()), describeEdit(e))
	}
	return t.flush()
}

// describeEdit is one line saying what an edit did.
func describeEdit(e *v1.ReferenceEdit) string {
	var s string
	switch e.Kind {
	case "set":
		s = fmt.Sprintf("row %d %s: %s → %s", e.RowKey, e.Column, fmtRefValue(e.OldValue), fmtRefValue(e.NewValue))
	case "insert":
		s = fmt.Sprintf("added row %d", e.RowKey)
	case "delete":
		s = fmt.Sprintf("deleted row %d", e.RowKey)
	case "add_column":
		s = fmt.Sprintf("added column %s %s", e.Column, e.GetNewValue())
	default:
		s = e.Kind
	}
	if e.Reverts != nil {
		s += fmt.Sprintf(" (reverts %d)", *e.Reverts)
	}
	return s
}

func fmtRefValue(v *string) string {
	if v == nil {
		return "NULL"
	}
	return strconv.Quote(*v)
}
