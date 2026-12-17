package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// panelGuesses are the column names a panel's columns usually have, most likely first.
var panelGuesses = map[string][]string{
	"entity":  {"country", "entity", "region", "iso3", "code", "country_name", "area"},
	"time":    {"year", "yr", "period", "time"},
	"measure": {"sheet", "measure", "indicator", "variable", "series", "metric"},
	"value":   {"value", "val", "amount", "obs_value"},
	"unit":    {"unit", "units", "uom"},
}

// maxPanelMeasures bounds the measures scaffold lists.
const maxPanelMeasures = 2000

func (a *app) cubeScaffoldCmd() *cobra.Command {
	var panel bool
	var name, output string
	cols := map[string]*string{}
	cmd := &cobra.Command{
		Use:   "scaffold TABLE --panel",
		Short: "Write a panel cube's YAML for a long table (entity × year × measure → value)",
		Long: "Write the YAML of a panel cube over TABLE: a long table with one value per entity, year and measure.\n" +
			"The panel block names the columns (guessed from their names unless given) and lists every distinct\n" +
			"value of the measure column as a measure, named by its slug, with its unit when the table has a\n" +
			"unit column. Review it (mark intensities and shares additive: false), then `cubes apply` it.",
		Example: "  workbench cubes scaffold ei_series --panel > ei.yaml\n" +
			"  workbench cubes scaffold wb_indicators --panel --entity country_code --measure indicator -o wb.yaml",
		Args: cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if !panel {
				return usageError("only panel cubes are scaffolded for now: add --panel (other cubes: the web editor suggests one for a table)")
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().catalog.GetTable(ctx, connect.NewRequest(&v1.GetTableRequest{WorkspaceId: ws, Name: args[0]}))
			if err != nil {
				return err
			}
			var names []string
			for _, c := range res.Msg.Table.GetColumns() {
				names = append(names, c.Name)
			}
			pick := map[string]string{}
			for _, role := range []string{"entity", "time", "measure", "value", "unit"} {
				given := *cols[role]
				switch {
				case given != "" && !slices.Contains(names, given):
					return usageError("--%s %s: %s has no such column (columns: %s)", role, given, args[0], strings.Join(names, ", "))
				case given != "":
					pick[role] = given
				default:
					pick[role] = guessColumn(names, panelGuesses[role])
				}
				if pick[role] == "" && role != "unit" {
					return usageError("can't tell which column of %s is the %s: give --%s (columns: %s)", args[0], role, role, strings.Join(names, ", "))
				}
			}
			unit := "NULL"
			if pick["unit"] != "" {
				unit = "CASE WHEN count(DISTINCT " + quoteIdent(pick["unit"]) + ") = 1 THEN any_value(" + quoteIdent(pick["unit"]) + ") END"
			}
			m := quoteIdent(pick["measure"])
			sql := fmt.Sprintf("SELECT CAST(%s AS VARCHAR) AS m, CAST(%s AS VARCHAR) AS u FROM %s WHERE %s IS NOT NULL GROUP BY 1 ORDER BY 1",
				m, unit, quoteIdent(args[0]), m)
			rows, err := a.queryRows(ctx, ws, sql, maxPanelMeasures+1)
			if err != nil {
				return err
			}
			if len(rows) > maxPanelMeasures {
				return usageError("%s has more than %d distinct values; is it the measure column? (give --measure)", pick["measure"], maxPanelMeasures)
			}
			if name == "" {
				name = cubeNameOf(args[0])
			}
			var measures []panelValue
			for _, r := range rows {
				var v panelValue
				_ = json.Unmarshal(r[0], &v.from)
				_ = json.Unmarshal(r[1], &v.unit)
				measures = append(measures, v)
			}
			out := cmd.OutOrStdout()
			if output != "" {
				f, err := os.Create(output)
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				out = f
			}
			if err := writePanelYAML(out, name, args[0], pick, measures); err != nil {
				return err
			}
			if output != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "wrote %s (%d measures); review it, then: %s\n", output, len(measures), cmdLine("cubes apply -f "+output))
			}
			return nil
		}),
	}
	f := cmd.Flags()
	f.BoolVar(&panel, "panel", false, "scaffold a panel cube (required)")
	f.StringVar(&name, "name", "", "the cube's name (default: from the table's)")
	f.StringVarP(&output, "output", "o", "", "write the YAML to a file instead of stdout")
	for _, role := range []string{"entity", "time", "measure", "value", "unit"} {
		cols[role] = new(string)
		f.StringVar(cols[role], role, "", "the "+role+" column (default: guessed from the column names)")
	}
	return cmd
}

type panelValue struct{ from, unit string }

func guessColumn(names, guesses []string) string {
	for _, g := range guesses {
		for _, n := range names {
			if strings.EqualFold(n, g) {
				return n
			}
		}
	}
	return ""
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// measureSlug names a measure value as the server does (cube.Slug): "Wind generation" → wind_generation.
func measureSlug(v string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(v), "_"), "_")
	if s != "" && s[0] >= '0' && s[0] <= '9' {
		s = "_" + s
	}
	return s
}

func cubeNameOf(table string) string {
	if s := measureSlug(table); s != "" && s != "new" {
		return s
	}
	return "panel"
}

// panelMemberName is a unique member name for a measure value: its slug, shortened and numbered as needed.
func panelMemberName(v string, used map[string]bool) string {
	base := measureSlug(v)
	if base == "" {
		base = "measure"
	}
	if base == "entity" || base == "year" {
		base += "_measure"
	}
	if len(base) > 60 {
		base = strings.TrimRight(base[:60], "_")
	}
	n := base
	for i := 2; used[n]; i++ {
		n = fmt.Sprintf("%s_%d", base, i)
	}
	used[n] = true
	return n
}

func writePanelYAML(w io.Writer, name, table string, cols map[string]string, measures []panelValue) error {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var sb strings.Builder
	fmt.Fprintf(&sb, "name: %s\nsql_table: %s\npanel:\n", name, q(table))
	for _, role := range []string{"entity", "time", "measure", "value", "unit"} {
		if cols[role] != "" {
			fmt.Fprintf(&sb, "  %s: %s\n", role, q(cols[role]))
		}
	}
	if len(measures) > 0 {
		sb.WriteString("  # Set additive: false on intensities and shares: they are never summed over entities.\n  measures:\n")
	}
	used := map[string]bool{}
	for _, m := range measures {
		fmt.Fprintf(&sb, "    %s: { from: %s", panelMemberName(m.from, used), q(m.from))
		if m.unit != "" {
			fmt.Fprintf(&sb, ", unit: %s", q(m.unit))
		}
		sb.WriteString(" }\n")
	}
	_, err := io.WriteString(w, sb.String())
	return err
}

// queryRows runs sql and returns up to limit rows.
func (a *app) queryRows(ctx context.Context, ws int64, sql string, limit int64) ([][]json.RawMessage, error) {
	stream, err := a.clients().query.RunQuery(ctx, connect.NewRequest(&v1.RunQueryRequest{WorkspaceId: ws, Sql: sql, Limit: &limit}))
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var rows [][]json.RawMessage
	done := false
	for stream.Receive() {
		switch ev := stream.Msg().Event.(type) {
		case *v1.RunQueryResponse_Rows:
			for _, r := range ev.Rows.JsonRows {
				vals, err := parseRow(r)
				if err != nil {
					return nil, err
				}
				rows = append(rows, vals)
			}
		case *v1.RunQueryResponse_Done:
			done = true
		case *v1.RunQueryResponse_Error:
			return nil, streamError("query failed", ev.Error)
		}
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	if !done {
		return nil, &Error{Code: ExitFailure, Message: "the result stream ended early"}
	}
	return rows, nil
}
