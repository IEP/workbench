package client

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func parseMaterialization(s string) (v1.Materialization, error) {
	switch strings.ToLower(s) {
	case "view":
		return v1.Materialization_MATERIALIZATION_VIEW, nil
	case "table":
		return v1.Materialization_MATERIALIZATION_TABLE, nil
	}
	return 0, usageError("--materialization must be view or table")
}

// analysisByName looks an analysis up by its name.
func (a *app) analysisByName(ctx context.Context, ws int64, name string) (*v1.Analysis, error) {
	res, err := a.clients().analyses.GetAnalysis(ctx, connect.NewRequest(&v1.GetAnalysisRequest{WorkspaceId: ws, Name: name}))
	if err != nil {
		return nil, err
	}
	return res.Msg.Analysis, nil
}

func (a *app) analysesCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List named analyses",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().analyses.ListAnalyses(ctx, connect.NewRequest(&v1.ListAnalysesRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "NAME", "MATERIALIZATION", "STATUS", "PARAMS", "DEPENDS ON", "USED BY", "UPDATED")
			for _, an := range res.Msg.Analyses {
				t.row(an.Name, enumName(an.Materialization), orDash(statusName(an.Status)), orDash(fmtParamTypes(an.Params)),
					orDash(strings.Join(slices.Concat(an.DependsOn, an.External), ", ")), orDash(strings.Join(an.UsedBy, ", ")), fmtTime(an.UpdatedAt))
			}
			return t.flush()
		}),
	}

	show := &cobra.Command{
		Use:   "show NAME",
		Short: "Show an analysis: SQL, materialization, parameters, dependencies",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			an, err := a.analysisByName(ctx, ws, args[0])
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), &v1.GetAnalysisResponse{Analysis: an})
			}
			return writeAnalysis(cmd.OutOrStdout(), an)
		}),
	}

	return group("analyses", "Named analyses: SQL saved as a view or table other SQL reads by name", []string{"analysis"},
		list, show, a.analysisSaveCmd(), a.analysisUpdateCmd(), a.analysisRefreshCmd(), a.analysisRenameCmd(),
		a.analysisStatusCmd())
}

func (a *app) analysisSaveCmd() *cobra.Command {
	var sqlFlag, file, notebook, cell, mat string
	cmd := &cobra.Command{
		Use:   "save NAME (--sql SQL | --file PATH | - | --notebook NOTEBOOK --cell CELL)",
		Short: "Save SQL, or a notebook's SQL cell, as a named analysis",
		Long: "Save SQL as a named analysis: a view (always current) or a table (a stored copy, refreshed on\n" +
			"demand or on a schedule). Saved from a notebook cell, the cell stays linked to the analysis.",
		Example: "  workbench analyses save monthly_revenue --sql \"SELECT date_trunc('month', day) AS month, sum(total) AS revenue FROM orders GROUP BY month\"\n" +
			"  workbench analyses save monthly_revenue --notebook 12 --cell 41 --materialization table\n" +
			"  workbench analyses save active_users --file active_users.sql",
		Args: cobra.RangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			m, err := parseMaterialization(mat)
			if err != nil {
				return err
			}
			fromCell := notebook != "" || cell != ""
			if fromCell && (notebook == "" || cell == "") {
				return usageError("--notebook and --cell go together")
			}
			req := &v1.CreateAnalysisRequest{Name: args[0], Materialization: m}
			if !fromCell {
				if req.Sql, err = sqlInput(cmd, args[1:], sqlFlag, file); err != nil {
					return err
				}
			} else if sqlFlag != "" || file != "" || len(args) > 1 {
				return usageError("give either SQL or --notebook/--cell, not both")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req.WorkspaceId = ws
			if fromCell {
				id, err := a.checkSQLCell(ctx, ws, notebook, cell)
				if err != nil {
					return err
				}
				req.CellId = &id
			}
			res, err := a.clients().analyses.CreateAnalysis(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			an, out := res.Msg.Analysis, cmd.OutOrStdout()
			fmt.Fprintf(out, "saved analysis %s as a %s\n", an.Name, enumName(an.Materialization))
			for _, w := range an.Warnings {
				fmt.Fprintf(out, "warning: %s\n", w)
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&sqlFlag, "sql", "", "the SELECT to save")
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the SQL from a file (- for stdin)")
	cmd.Flags().StringVar(&notebook, "notebook", "", "notebook id or title holding the cell")
	cmd.Flags().StringVar(&cell, "cell", "", "SQL cell id to save (the cell is linked to the analysis)")
	cmd.Flags().StringVarP(&mat, "materialization", "m", "view", "view or table")
	return cmd
}

// sqlInput is SQL given by --sql, --file, or a lone - argument (stdin).
func sqlInput(cmd *cobra.Command, args []string, sqlFlag, file string) (string, error) {
	if sqlFlag != "" {
		if file != "" || len(args) > 0 {
			return "", usageError("give the SQL once: --sql, --file or - for stdin")
		}
		return sqlFlag, nil
	}
	if len(args) > 0 && args[0] != "-" {
		return "", usageError("pass the SQL with --sql, --file PATH or - for stdin")
	}
	return readText(cmd, args, file)
}

// checkSQLCell confirms the cell is a SQL cell of the notebook, and returns its id.
func (a *app) checkSQLCell(ctx context.Context, ws int64, notebook, cell string) (int64, error) {
	cid, err := parseID("cell", cell)
	if err != nil {
		return 0, err
	}
	nb, err := a.notebookID(ctx, ws, notebook)
	if err != nil {
		return 0, err
	}
	res, err := a.getNotebook(ctx, ws, nb)
	if err != nil {
		return 0, err
	}
	if _, err := cellQuery(res, cid); err != nil {
		return 0, err
	}
	return cid, nil
}

func (a *app) analysisUpdateCmd() *cobra.Command {
	var sqlFlag, file, mat string
	cmd := &cobra.Command{
		Use:   "update NAME [--sql SQL | --file PATH | -] [--materialization view|table]",
		Short: "Publish new SQL and/or materialization; analyses using it are re-checked",
		Example: "  workbench analyses update monthly_revenue --file monthly_revenue.sql\n" +
			"  workbench analyses update monthly_revenue --materialization table",
		Args: cobra.RangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.UpdateAnalysisRequest{}
			if sqlFlag != "" || file != "" || len(args) > 1 {
				sql, err := sqlInput(cmd, args[1:], sqlFlag, file)
				if err != nil {
					return err
				}
				req.Sql = &sql
			}
			if cmd.Flags().Changed("materialization") {
				m, err := parseMaterialization(mat)
				if err != nil {
					return err
				}
				req.Materialization = m
			}
			if req.Sql == nil && req.Materialization == v1.Materialization_MATERIALIZATION_UNSPECIFIED {
				return usageError("nothing to change: give new SQL and/or --materialization")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			an, err := a.analysisByName(ctx, ws, args[0])
			if err != nil {
				return err
			}
			req.WorkspaceId, req.AnalysisId = ws, an.Id
			res, err := a.clients().analyses.UpdateAnalysis(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "updated analysis %s (%s)\n", res.Msg.Analysis.Name, enumName(res.Msg.Analysis.Materialization))
			for _, w := range res.Msg.Analysis.Warnings {
				fmt.Fprintf(out, "warning: %s\n", w)
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&sqlFlag, "sql", "", "the new SELECT")
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the new SQL from a file (- for stdin)")
	cmd.Flags().StringVarP(&mat, "materialization", "m", "", "view or table")
	return cmd
}

func (a *app) analysisRefreshCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "refresh NAME",
		Short: "Rebuild a table analysis now",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			an, err := a.analysisByName(ctx, ws, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().analyses.RefreshAnalysis(ctx, connect.NewRequest(&v1.RefreshAnalysisRequest{WorkspaceId: ws, AnalysisId: an.Id}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "refreshed %s at %s\n", res.Msg.Analysis.Name, fmtTime(res.Msg.Analysis.RefreshedAt))
			return err
		}),
	}
}

func (a *app) analysisRenameCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rename NAME NEW_NAME",
		Short: "Rename an analysis (refused while other analyses use it)",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			an, err := a.analysisByName(ctx, ws, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().analyses.RenameAnalysis(ctx, connect.NewRequest(&v1.RenameAnalysisRequest{WorkspaceId: ws, AnalysisId: an.Id, Name: args[1]}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "renamed analysis %s to %s\n", args[0], res.Msg.Analysis.Name)
			return err
		}),
	}
}

func (a *app) analysisStatusCmd() *cobra.Command {
	var note string
	cmd := &cobra.Command{
		Use:   "status NAME certified|deprecated|none [--note TEXT]",
		Short: "Certify or deprecate an analysis, or clear its status (owners)",
		Long: "Certified marks an analysis as reviewed and safe to build on; changing its SQL clears it.\n" +
			"Deprecated keeps it for what still reads it, but saving an analysis that reads it warns, with the note.",
		Example: "  workbench analyses status monthly_revenue certified\n" +
			"  workbench analyses status old_revenue deprecated --note \"Use monthly_revenue instead\"\n" +
			"  workbench analyses status old_revenue none",
		Args: cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			var status v1.AnalysisStatus
			switch strings.ToLower(args[1]) {
			case "certified", "certify":
				status = v1.AnalysisStatus_ANALYSIS_STATUS_CERTIFIED
			case "deprecated", "deprecate":
				status = v1.AnalysisStatus_ANALYSIS_STATUS_DEPRECATED
			case "none", "clear":
				status = v1.AnalysisStatus_ANALYSIS_STATUS_UNSPECIFIED
			default:
				return usageError("status must be certified, deprecated or none")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			an, err := a.analysisByName(ctx, ws, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().analyses.SetAnalysisStatus(ctx, connect.NewRequest(&v1.SetAnalysisStatusRequest{
				WorkspaceId: ws, AnalysisId: an.Id, Status: status, Note: note,
			}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			if name := statusName(res.Msg.Analysis.Status); name != "" {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is %s\n", res.Msg.Analysis.Name, name)
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "cleared the status of %s\n", res.Msg.Analysis.Name)
			}
			return err
		}),
	}
	cmd.Flags().StringVar(&note, "note", "", "why, or what to use instead")
	return cmd
}

// statusName is certified, deprecated or "" for none.
func statusName(s v1.AnalysisStatus) string {
	if s == v1.AnalysisStatus_ANALYSIS_STATUS_UNSPECIFIED {
		return ""
	}
	return enumName(s)
}

func writeAnalysis(w io.Writer, an *v1.Analysis) error {
	fmt.Fprintf(w, "%s  (%s)\n", an.Name, enumName(an.Materialization))
	if name := statusName(an.Status); name != "" {
		line := name
		if an.StatusNote != nil {
			line += ": " + *an.StatusNote
		}
		fmt.Fprintf(w, "status: %s\n", line)
	}
	if len(an.Params) > 0 {
		fmt.Fprintf(w, "parameters: %s (read as %s(%s))\n", fmtParamTypes(an.Params), an.Name, paramCallExample(an.Params))
	}
	if len(an.DependsOn) > 0 {
		fmt.Fprintf(w, "depends on: %s\n", strings.Join(an.DependsOn, ", "))
	}
	if len(an.External) > 0 {
		fmt.Fprintf(w, "reads directly: %s\n", strings.Join(an.External, ", "))
	}
	if len(an.UsedBy) > 0 {
		fmt.Fprintf(w, "used by: %s\n", strings.Join(an.UsedBy, ", "))
	}
	if an.NotebookId != nil && an.CellId != nil {
		fmt.Fprintf(w, "linked cell: notebook %d, cell %d\n", *an.NotebookId, *an.CellId)
	}
	fmt.Fprintf(w, "updated %s, refreshed %s\n", fmtTime(an.UpdatedAt), fmtTime(an.RefreshedAt))
	_, err := fmt.Fprintf(w, "sql:\n%s\n", indent(an.Sql, "  "))
	return err
}
