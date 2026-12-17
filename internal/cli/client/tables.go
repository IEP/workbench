package client

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func (a *app) tablesCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List the workspace's tables and views",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().workspaces.ListTables(ctx, connect.NewRequest(&v1.ListTablesRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "NAME", "KIND", "ENGINE", "ROWS", "COLUMNS")
			for _, tb := range res.Msg.Tables {
				t.row(tb.Name, enumName(tb.Kind), tb.Engine, fmtOptInt(tb.Rows), strconv.Itoa(len(tb.Columns)))
			}
			return t.flush()
		}),
	}

	describe := &cobra.Command{
		Use:     "describe TABLE",
		Aliases: []string{"show"},
		Short:   "Show a table's columns, kind, rows, dependencies and refresh schedule",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.GetTable(ctx, connect.NewRequest(&v1.GetTableRequest{WorkspaceId: ws, Name: args[0]}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeTableDetail(cmd.OutOrStdout(), res.Msg.Table)
		}),
	}

	profile := &cobra.Command{
		Use:   "profile TABLE",
		Short: "Per column: nulls, distinct values, min/max, quartiles and most common values",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.ProfileTable(ctx, connect.NewRequest(&v1.ProfileTableRequest{WorkspaceId: ws, Name: args[0]}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeProfile(cmd.OutOrStdout(), res.Msg)
		}),
	}

	refresh := &cobra.Command{
		Use:   "refresh TABLE",
		Short: "Rebuild a snapshot import or table analysis now",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.RefreshTable(ctx, connect.NewRequest(&v1.RefreshTableRequest{WorkspaceId: ws, Name: args[0]}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), orDefault(res.Msg.Message, "refreshed "+args[0]))
			return err
		}),
	}

	var every int32
	var clearSchedule bool
	schedule := &cobra.Command{
		Use:   "schedule TABLE (--every MINUTES | --clear)",
		Short: "Set or clear the refresh schedule of a snapshot import or table analysis",
		Example: "  workbench tables schedule orders --every 60\n" +
			"  workbench tables schedule orders --clear",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.ScheduleTableRequest{Name: args[0]}
			switch set := cmd.Flags().Changed("every"); {
			case set && clearSchedule:
				return usageError("use either --every or --clear")
			case set:
				req.EveryMinutes = &every
			case !clearSchedule:
				return usageError("give --every MINUTES (5–10080) or --clear")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req.WorkspaceId = ws
			res, err := a.clients().catalog.ScheduleTable(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			if s := res.Msg.Schedule; s != nil && s.EveryMinutes != nil {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s refreshes every %d minutes\n", args[0], *s.EveryMinutes)
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s has no refresh schedule\n", args[0])
			}
			return err
		}),
	}
	schedule.Flags().Int32Var(&every, "every", 0, "refresh every N minutes (5–10080)")
	schedule.Flags().BoolVar(&clearSchedule, "clear", false, "remove the schedule")

	var cascade, yes bool
	drop := &cobra.Command{
		Use:   "drop TABLE --yes [--cascade]",
		Short: "Delete a table or analysis, and with --cascade the saved analyses built on it",
		Long: "Delete a table or analysis. The data is gone for good, so --yes is required.\n" +
			"While saved analyses read it the drop is refused and names them; --cascade drops them too.",
		Example: "  workbench tables drop heesi_long --yes",
		Args:    cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if !yes {
				return usageError("dropping %s deletes its data for good; add --yes to confirm", args[0])
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.DeleteTable(ctx, connect.NewRequest(&v1.DeleteTableRequest{
				WorkspaceId: ws, Name: args[0], Cascade: cascade,
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			for _, name := range res.Msg.Dropped {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), "dropped "+name); err != nil {
					return err
				}
			}
			return nil
		}),
	}
	drop.Flags().BoolVar(&yes, "yes", false, "confirm that the data should be deleted")
	drop.Flags().BoolVar(&cascade, "cascade", false, "also drop the saved analyses that read it, deepest first")

	var noteColumn, noteFile string
	var clearNote bool
	note := &cobra.Command{
		Use:   "note TABLE [--column COLUMN] (TEXT | --file PATH | - | --clear)",
		Short: "Set or clear the note on a table or column: a caveat, a unit, how it may be summed",
		Long: "Set or clear the note on a table or one of its columns. Notes show in tables describe, the\n" +
			"web UI and the assistant's view of the table, so caveats travel with the data. At most 2000 characters.",
		Example: "  workbench tables note ei_series \"Never sum across entity_type: regions already include their countries.\"\n" +
			"  workbench tables note heesi_values --column coal \"Series break in 2022: the method changed.\"\n" +
			"  workbench tables note heesi_values --column coal --clear",
		Args: cobra.MinimumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			text := ""
			if clearNote {
				if len(args) > 1 || noteFile != "" {
					return usageError("--clear takes no text")
				}
			} else {
				var err error
				if text, err = readText(cmd, args[1:], noteFile); err != nil {
					return err
				}
				if strings.TrimSpace(text) == "" {
					return usageError("the note is empty; use --clear to remove a note")
				}
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.SetTableNoteRequest{WorkspaceId: ws, Table: args[0], Description: text}
			if noteColumn != "" {
				req.Column = &noteColumn
			}
			res, err := a.clients().catalog.SetTableNote(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			what := res.Msg.Table.GetName()
			if noteColumn != "" {
				what += "." + noteColumn
			}
			verb := "noted "
			if clearNote {
				verb = "cleared the note on "
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), verb+what)
			return err
		}),
	}
	note.Flags().StringVar(&noteColumn, "column", "", "the column to note (default: the table itself)")
	note.Flags().StringVarP(&noteFile, "file", "f", "", "read the note from a file (- for stdin)")
	note.Flags().BoolVar(&clearNote, "clear", false, "remove the note")

	cmds := append([]*cobra.Command{list, describe, profile, refresh, schedule, note, drop}, a.referenceCmds()...)
	return group("tables", "Browse, profile, refresh, annotate, edit and drop the workspace's tables", []string{"table"}, cmds...)
}

func writeTableDetail(w io.Writer, t *v1.TableDetail) error {
	fmt.Fprintf(w, "%s  (%s, %s)\n", t.Name, enumName(t.Kind), orDash(t.Engine))
	if t.Description != "" {
		fmt.Fprintf(w, "note: %s\n", indentRest(t.Description, "  "))
	}
	fmt.Fprintf(w, "rows: %s", fmtOptInt(t.Rows))
	if t.Bytes != nil {
		fmt.Fprintf(w, "  bytes: %d", *t.Bytes)
	}
	fmt.Fprintln(w)
	if t.Editable {
		fmt.Fprintln(w, "editable: reference table, rows keyed by _row_id (tables rows, set, history)")
	}
	if s := t.Source; s != nil {
		fmt.Fprintf(w, "source: %s", s.Kind)
		if s.Origin != nil {
			fmt.Fprintf(w, " from %s", *s.Origin)
		}
		fmt.Fprintf(w, ", refreshed %s\n", fmtTime(s.RefreshedAt))
	}
	if an := t.Analysis; an != nil {
		fmt.Fprintf(w, "analysis: %s, refreshed %s\n", enumName(an.Materialization), fmtTime(an.RefreshedAt))
		if len(an.Params) > 0 {
			fmt.Fprintf(w, "parameters: %s (read as %s(%s))\n", fmtParamTypes(an.Params), t.Name, paramCallExample(an.Params))
		}
	}
	if len(t.DependsOn) > 0 {
		fmt.Fprintf(w, "depends on: %s\n", strings.Join(t.DependsOn, ", "))
	}
	if len(t.UsedBy) > 0 {
		fmt.Fprintf(w, "used by: %s\n", strings.Join(t.UsedBy, ", "))
	}
	if s := t.Schedule; s != nil {
		if s.EveryMinutes != nil {
			fmt.Fprintf(w, "schedule: every %d minutes, last attempt %s", *s.EveryMinutes, fmtTime(s.LastAttemptAt))
		} else {
			fmt.Fprint(w, "schedule: none")
		}
		if s.LastError != nil {
			fmt.Fprintf(w, ", last error: %s", *s.LastError)
		}
		fmt.Fprintln(w)
	}
	if an := t.Analysis; an != nil && an.Sql != "" {
		fmt.Fprintf(w, "sql:\n%s\n", indent(an.Sql, "  "))
	}
	fmt.Fprintln(w)
	noted := slices.ContainsFunc(t.Columns, func(c *v1.Column) bool { return c.Description != "" })
	if !noted {
		tb := newTable(w, "COLUMN", "TYPE")
		for _, c := range t.Columns {
			tb.row(c.Name, c.Type)
		}
		return tb.flush()
	}
	tb := newTable(w, "COLUMN", "TYPE", "NOTE")
	for _, c := range t.Columns {
		tb.row(c.Name, c.Type, orDash(strings.Join(strings.Fields(c.Description), " ")))
	}
	return tb.flush()
}

// indentRest indents every line of s after the first.
func indentRest(s, prefix string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n"+prefix)
}

// fmtParamTypes lists placeholder name:type pairs in name order.
func fmtParamTypes(params map[string]string) string {
	names := sortedKeys(params)
	for i, n := range names {
		names[i] = n + ":" + params[n]
	}
	return strings.Join(names, ", ")
}

func paramCallExample(params map[string]string) string {
	names := sortedKeys(params)
	for i, n := range names {
		names[i] = n + " = …"
	}
	return strings.Join(names, ", ")
}

func sortedKeys(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

func writeProfile(w io.Writer, p *v1.ProfileTableResponse) error {
	fmt.Fprintf(w, "rows: %d", p.Rows)
	if p.Sampled {
		fmt.Fprint(w, " (profiled the first rows only)")
	}
	fmt.Fprintln(w)
	t := newTable(w, "COLUMN", "TYPE", "NULLS", "DISTINCT", "MIN", "MAX", "QUARTILES", "TOP")
	for _, c := range p.Columns {
		q := "-"
		if c.HasQuartiles {
			parts := make([]string, len(c.Quartiles))
			for i, v := range c.Quartiles {
				if math.IsNaN(v) {
					parts[i] = "-"
				} else {
					parts[i] = strconv.FormatFloat(v, 'g', 6, 64)
				}
			}
			q = strings.Join(parts, " / ")
		}
		top := "-"
		if c.HasTop && len(c.Top) > 0 {
			parts := make([]string, 0, 3)
			for i, v := range c.Top {
				if i == 3 {
					break
				}
				parts = append(parts, fmt.Sprintf("%s (%d)", truncate(v.Value, 20), v.Count))
			}
			top = strings.Join(parts, ", ")
		}
		t.row(c.Name, c.Type, strconv.FormatInt(c.Nulls, 10), strconv.FormatInt(c.Distinct, 10),
			truncate(fmtOptStr(c.Min), 24), truncate(fmtOptStr(c.Max), 24), q, top)
	}
	return t.flush()
}

func (a *app) lineageCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "lineage",
		Short: "Show how imports, remote origins, analyses and tables depend on each other",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.GetLineage(ctx, connect.NewRequest(&v1.GetLineageRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			return writeLineage(cmd.OutOrStdout(), res.Msg)
		}),
	}
}

func writeLineage(w io.Writer, l *v1.GetLineageResponse) error {
	labels := map[string]string{}
	t := newTable(w, "NODE", "KIND", "ROWS", "NOTES")
	for _, n := range l.Nodes {
		label := n.Label
		if n.Kind == "cube" {
			label = "cube " + label // a cube is often named like the table it reads
		}
		labels[n.Id] = label
		var notes []string
		if n.Broken {
			notes = append(notes, "broken")
		}
		if n.Detail != nil && *n.Detail != "" && *n.Detail != n.Kind {
			notes = append(notes, *n.Detail)
		}
		t.row(label, n.Kind, fmtOptInt(n.Rows), orDash(strings.Join(notes, "; ")))
	}
	if err := t.flush(); err != nil {
		return err
	}
	if len(l.Edges) == 0 {
		return nil
	}
	fmt.Fprintln(w, "\nflows:")
	for _, e := range l.Edges {
		fmt.Fprintf(w, "  %s -> %s\n", orDefault(labels[e.From], e.From), orDefault(labels[e.To], e.To))
	}
	return nil
}

func (a *app) sourcesCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List imported data sources",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.ListSources(ctx, connect.NewRequest(&v1.ListSourcesRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "ID", "TABLE", "KIND", "ORIGIN", "ROWS", "MODE", "REFRESHED")
			for _, s := range res.Msg.Sources {
				mode := "snapshot"
				if s.Refreshable {
					mode = "snapshot (refreshable)"
				}
				t.row(strconv.FormatInt(s.Id, 10), s.Table, s.Kind, truncate(fmtOptStr(s.Origin), 60),
					fmtOptInt(s.RowCount), mode, fmtTime(s.RefreshedAt))
			}
			return t.flush()
		}),
	}
	return group("sources", "Imported data sources", []string{"source"}, list)
}
