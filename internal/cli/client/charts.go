package client

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// chartTypes are the chart types the server draws.
func chartTypes() []string {
	return []string{"bar", "line", "area", "scatter", "pie", "combo", "histogram", "heatmap", "kpi"}
}

func checkChartType(t string) error {
	if slices.Contains(chartTypes(), t) {
		return nil
	}
	return usageError("unknown chart type %q: want one of %s", t, strings.Join(chartTypes(), ", "))
}

// splitColumns accepts --y given several times and/or as a comma-separated list.
func splitColumns(vals []string) []string {
	var cols []string
	for _, v := range vals {
		for _, c := range strings.Split(v, ",") {
			if c = strings.TrimSpace(c); c != "" {
				cols = append(cols, c)
			}
		}
	}
	return cols
}

// chartFlags are the chart options shared by create and update.
type chartFlags struct {
	source string
	typ    string
	x      string
	y      []string
	xLabel string
	yLabel string
	labels []string
}

// chartArgs are parsed chart flags; nil fields were not given and are left to the server.
type chartArgs struct {
	source         *int64
	typ, x         *string
	y              []string
	xLabel, yLabel *string
	labels         map[string]string
}

func (f *chartFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.source, "source", "", "id of the SQL cell whose result is plotted")
	cmd.Flags().StringVarP(&f.typ, "type", "t", "", "chart type: "+strings.Join(chartTypes(), ", "))
	cmd.Flags().StringVar(&f.x, "x", "", "column for the x axis (pie: the labels)")
	cmd.Flags().StringArrayVar(&f.y, "y", nil, "value column(s), comma-separated or repeated (pie: the first)")
	cmd.Flags().StringVar(&f.xLabel, "x-label", "", "x axis title (\"\" removes it)")
	cmd.Flags().StringVar(&f.yLabel, "y-label", "", "y axis title (\"\" removes it)")
	cmd.Flags().StringArrayVar(&f.labels, "label", nil, "name shown for a value column, COL=NAME, repeated (COL= removes it)")
}

// parsed checks the flags.
func (f *chartFlags) parsed(cmd *cobra.Command) (chartArgs, error) {
	var a chartArgs
	if cmd.Flags().Changed("source") {
		id, err := parseID("cell", f.source)
		if err != nil {
			return chartArgs{}, err
		}
		a.source = &id
	}
	if cmd.Flags().Changed("type") {
		t := strings.ToLower(strings.TrimSpace(f.typ))
		if err := checkChartType(t); err != nil {
			return chartArgs{}, err
		}
		a.typ = &t
	}
	if cmd.Flags().Changed("x") {
		a.x = &f.x
	}
	if cmd.Flags().Changed("x-label") {
		a.xLabel = &f.xLabel
	}
	if cmd.Flags().Changed("y-label") {
		a.yLabel = &f.yLabel
	}
	for _, l := range f.labels {
		col, name, ok := strings.Cut(l, "=")
		if col = strings.TrimSpace(col); !ok || col == "" {
			return chartArgs{}, usageError("--label wants COL=NAME, got %q", l)
		}
		if a.labels == nil {
			a.labels = map[string]string{}
		}
		a.labels[col] = name
	}
	a.y = splitColumns(f.y)
	return a, nil
}

// empty reports whether no option was given.
func (a chartArgs) empty() bool {
	return a.source == nil && a.typ == nil && a.x == nil && len(a.y) == 0 && a.xLabel == nil && a.yLabel == nil && len(a.labels) == 0
}

func (a *app) chartsCmd() *cobra.Command {
	var cf chartFlags
	var position int32
	create := &cobra.Command{
		Use:   "create NOTEBOOK --source CELL [--type TYPE] [--x COL] [--y COL,...] [--x-label T] [--y-label T] [--label COL=NAME]",
		Short: "Add a chart cell plotting a SQL cell's result",
		Long: "Add a chart cell plotting a SQL cell of the same notebook. The server checks the columns\n" +
			"against the cell's result; x defaults to the first column, y to the first numeric one.",
		Example: "  workbench charts create 12 --source 41 --type line --x month --y revenue,orders\n" +
			"  workbench charts create 12 --source 41 --type kpi --y total --label 'total=Total orders'",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ca, err := cf.parsed(cmd)
			if err != nil {
				return err
			}
			if ca.source == nil {
				return usageError("--source CELL is required")
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			req := &v1.CreateChartRequest{
				WorkspaceId: ws, NotebookId: nb, SourceCellId: *ca.source, Type: ca.typ, X: ca.x, Y: ca.y,
				XLabel: ca.xLabel, YLabel: ca.yLabel, Labels: ca.labels,
			}
			if cmd.Flags().Changed("position") {
				req.Position = &position
			}
			res, err := a.clients().notebooks.CreateChart(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			return a.printChart(cmd, "created", res.Msg.Cell, res.Msg)
		}),
	}
	cf.add(create)
	create.Flags().Int32Var(&position, "position", 0, "0-based position (default: last)")

	var uf chartFlags
	update := &cobra.Command{
		Use:   "update NOTEBOOK CELL [--source CELL] [--type TYPE] [--x COL] [--y COL,...] [--x-label T] [--y-label T] [--label COL=NAME]",
		Short: "Change a chart cell; options not given stay as they are",
		Example: "  workbench charts update 12 43 --type bar --y revenue\n" +
			"  workbench charts update 12 43 --y-label 'USD' --label 'revenue=Revenue' --label 'orders='",
		Args: cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			cell, err := parseID("cell", args[1])
			if err != nil {
				return err
			}
			ca, err := uf.parsed(cmd)
			if err != nil {
				return err
			}
			if ca.empty() {
				return usageError("nothing to change: give --source, --type, --x, --y, --x-label, --y-label or --label")
			}
			ws, nb, err := a.notebookArg(ctx, args[0])
			if err != nil {
				return err
			}
			res, err := a.clients().notebooks.UpdateChart(ctx, connect.NewRequest(&v1.UpdateChartRequest{
				WorkspaceId: ws, NotebookId: nb, CellId: cell, SourceCellId: ca.source, Type: ca.typ, X: ca.x, Y: ca.y,
				XLabel: ca.xLabel, YLabel: ca.yLabel, Labels: ca.labels,
			}))
			if err != nil {
				return err
			}
			return a.printChart(cmd, "updated", res.Msg.Cell, res.Msg)
		}),
	}
	uf.add(update)

	return group("charts", "Create and change chart cells", []string{"chart"}, create, update)
}

func (a *app) printChart(cmd *cobra.Command, verb string, c *v1.Cell, msg proto.Message) error {
	if a.json {
		return printJSON(cmd.OutOrStdout(), msg)
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s chart cell %d at position %d: %s\n", verb, c.Id, c.Position, describeChart(c, nil))
	return err
}
