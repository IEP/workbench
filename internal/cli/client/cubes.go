package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func (a *app) cubesCmd() *cobra.Command {
	list := &cobra.Command{
		Use:   "list",
		Short: "List cubes: their members and pre-aggregations",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().cubes.ListCubes(ctx, connect.NewRequest(&v1.ListCubesRequest{WorkspaceId: ws}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			t := newTable(cmd.OutOrStdout(), "NAME", "DIMENSIONS", "MEASURES", "JOINS", "PRE-AGGREGATIONS", "UPDATED")
			for _, c := range res.Msg.Cubes {
				ready := 0
				for _, p := range c.PreAggregations {
					if p.Ready {
						ready++
					}
				}
				pre := "-"
				if len(c.PreAggregations) > 0 {
					pre = fmt.Sprintf("%d (%d ready)", len(c.PreAggregations), ready)
				}
				t.row(c.Name, fmt.Sprint(len(c.Dimensions)), fmt.Sprint(len(c.Measures)), orDash(strings.Join(c.Joins, ", ")), pre, fmtTime(c.UpdatedAt))
			}
			return t.flush()
		}),
	}

	var rawYAML bool
	show := &cobra.Command{
		Use:   "show NAME",
		Short: "Show a cube's members and pre-aggregations (--yaml: its YAML, to edit and apply)",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().cubes.GetCube(ctx, connect.NewRequest(&v1.GetCubeRequest{WorkspaceId: ws, Name: args[0]}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			if rawYAML {
				_, err := io.WriteString(cmd.OutOrStdout(), res.Msg.Cube.Yaml)
				return err
			}
			return writeCube(cmd.OutOrStdout(), res.Msg.Cube)
		}),
	}
	show.Flags().BoolVar(&rawYAML, "yaml", false, "print only the cube's YAML")

	return group("cubes", "Cubes: measures and dimensions over the workspace's tables, defined in YAML", []string{"cube"},
		list, show, a.cubeValidateCmd(), a.cubeApplyCmd(), a.cubeRefreshCmd(), a.cubeQueryCmd(), a.cubeScaffoldCmd())
}

func writeCube(w io.Writer, c *v1.Cube) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s", c.Name)
	if c.Title != "" && c.Title != c.Name {
		fmt.Fprintf(&sb, " (%s)", c.Title)
	}
	sb.WriteString("\n")
	if c.Description != "" {
		fmt.Fprintf(&sb, "%s\n", c.Description)
	}
	if len(c.Joins) > 0 {
		fmt.Fprintf(&sb, "joins: %s\n", strings.Join(c.Joins, ", "))
	}
	if len(c.DependsOn) > 0 {
		fmt.Fprintf(&sb, "reads: %s\n", strings.Join(c.DependsOn, ", "))
	}
	if c.Panel != nil {
		fmt.Fprintf(&sb, "panel: by %s and %s; measures take modifiers such as :yoy (see %s)\n", c.Panel.EntityDimension, c.Panel.YearDimension, cmdLine("cubes query --help"))
	}
	for _, p := range c.Problems {
		fmt.Fprintf(&sb, "problem: %s\n", problemText(p))
	}
	if c.Building {
		sb.WriteString("pre-aggregations: building in the background\n")
	}
	if c.BuildError != nil {
		fmt.Fprintf(&sb, "last build failed: %s\n", *c.BuildError)
	}
	if _, err := io.WriteString(w, sb.String()); err != nil {
		return err
	}
	section := func(title string, ms []*v1.CubeMember) error {
		if len(ms) == 0 {
			return nil
		}
		if _, err := fmt.Fprintf(w, "\n%s:\n", title); err != nil {
			return err
		}
		t := newTable(w, "  MEMBER", "TYPE", "TITLE", "DESCRIPTION")
		for _, m := range ms {
			title := m.Title
			if m.Unit != "" {
				title += " (" + m.Unit + ")"
			}
			t.row("  "+m.Name, orDash(m.Type), title, orDash(oneLine(m.Description)))
		}
		return t.flush()
	}
	if err := section("dimensions", c.Dimensions); err != nil {
		return err
	}
	if err := section("measures", c.Measures); err != nil {
		return err
	}
	if err := section("segments", c.Segments); err != nil {
		return err
	}
	if len(c.PreAggregations) > 0 {
		if _, err := fmt.Fprintf(w, "\npre-aggregations:\n"); err != nil {
			return err
		}
		t := newTable(w, "  NAME", "TABLE", "MEASURES", "BY", "READY", "REFRESHED", "EVERY")
		for _, p := range c.PreAggregations {
			by := slices.Clone(p.Dimensions)
			if p.TimeDimension != "" {
				by = append(by, p.TimeDimension+" by "+p.Granularity)
			}
			every := "-"
			if p.RefreshEveryMinutes != nil {
				every = fmt.Sprintf("%dm", *p.RefreshEveryMinutes)
			}
			ready := "no"
			if p.Ready {
				ready = "yes"
			}
			if p.RefreshError != nil {
				ready += " (last refresh failed: " + oneLine(*p.RefreshError) + ")"
			}
			t.row("  "+p.Name, p.Table, strings.Join(p.Measures, ", "), orDash(strings.Join(by, ", ")), ready, fmtTime(p.RefreshedAt), every)
		}
		return t.flush()
	}
	return nil
}

func problemText(p *v1.CubeProblem) string {
	if p.Line > 0 {
		return fmt.Sprintf("line %d: %s", p.Line, p.Message)
	}
	return p.Message
}

// cubeName reads a cube's name from its YAML (the server validates the rest).
func cubeName(src string) (string, error) {
	var head struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal([]byte(src), &head); err != nil || strings.TrimSpace(head.Name) == "" {
		return "", usageError("the YAML has no name: (a cube starts with name: <cube name>)")
	}
	return strings.TrimSpace(head.Name), nil
}

// existingCube reports whether the workspace has a cube called name.
func (a *app) existingCube(ctx context.Context, ws int64, name string) (bool, error) {
	res, err := a.clients().cubes.ListCubes(ctx, connect.NewRequest(&v1.ListCubesRequest{WorkspaceId: ws}))
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(res.Msg.Cubes, func(c *v1.Cube) bool { return c.Name == name }), nil
}

func (a *app) cubeValidateCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:     "validate (--file PATH | -)",
		Short:   "Check a cube's YAML against the workspace without saving it",
		Example: "  workbench cubes validate -f orders.yaml",
		Args:    cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			src, err := readText(cmd, args, file)
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req := &v1.ValidateCubeRequest{WorkspaceId: ws, Yaml: src}
			if name, err := cubeName(src); err == nil {
				if ok, err := a.existingCube(ctx, ws, name); err != nil {
					return err
				} else if ok {
					req.Name = &name
				}
			}
			res, err := a.clients().cubes.ValidateCube(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if a.json {
				if err := printJSON(cmd.OutOrStdout(), res.Msg); err != nil {
					return err
				}
			} else if len(res.Msg.Problems) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "ok: %s has %d dimensions, %d measures\n", res.Msg.Cube.GetName(), len(res.Msg.Cube.GetDimensions()), len(res.Msg.Cube.GetMeasures()))
			}
			if len(res.Msg.Problems) > 0 {
				lines := make([]string, len(res.Msg.Problems))
				for i, p := range res.Msg.Problems {
					lines[i] = problemText(p)
				}
				return &Error{Code: ExitInvalid, Message: strings.Join(lines, "\n")}
			}
			return nil
		}),
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the YAML from a file (- for stdin)")
	return cmd
}

func (a *app) cubeApplyCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "apply (--file PATH | -)",
		Short: "Create a cube from YAML, or update the cube of that name",
		Long: "Create a cube from YAML, or replace the YAML of the cube with that name. Its pre-aggregations\n" +
			"are built (or rebuilt when they changed) in the background; `cubes show` says when they're ready\n" +
			"or why a build failed. Queries use the cube's own tables until then.",
		Example: "  workbench cubes apply -f orders.yaml",
		Args:    cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			src, err := readText(cmd, args, file)
			if err != nil {
				return err
			}
			name, err := cubeName(src)
			if err != nil {
				return err
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			exists, err := a.existingCube(ctx, ws, name)
			if err != nil {
				return err
			}
			var c *v1.Cube
			var warnings []string
			verb := "created"
			if exists {
				res, err := a.clients().cubes.UpdateCube(ctx, connect.NewRequest(&v1.UpdateCubeRequest{WorkspaceId: ws, Name: name, Yaml: src}))
				if err != nil {
					return err
				}
				c, warnings, verb = res.Msg.Cube, res.Msg.Warnings, "updated"
				if a.json {
					return printJSON(cmd.OutOrStdout(), res.Msg)
				}
			} else {
				res, err := a.clients().cubes.CreateCube(ctx, connect.NewRequest(&v1.CreateCubeRequest{WorkspaceId: ws, Yaml: src}))
				if err != nil {
					return err
				}
				c, warnings = res.Msg.Cube, res.Msg.Warnings
				if a.json {
					return printJSON(cmd.OutOrStdout(), res.Msg)
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s cube %s (%d dimensions, %d measures, %d pre-aggregations)\n",
				verb, c.Name, len(c.Dimensions), len(c.Measures), len(c.PreAggregations))
			if c.Building {
				fmt.Fprintf(cmd.ErrOrStderr(), "building pre-aggregations in the background; see: %s\n", cmdLine("cubes show "+c.Name))
			}
			for _, w := range warnings {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+w)
			}
			return nil
		}),
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "read the YAML from a file (- for stdin)")
	return cmd
}

func (a *app) cubeRefreshCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "refresh CUBE PRE_AGGREGATION",
		Short:   "Rebuild a cube's pre-aggregation now",
		Example: "  workbench cubes refresh orders daily",
		Args:    cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			res, err := a.clients().cubes.RefreshPreAggregation(ctx, connect.NewRequest(&v1.RefreshPreAggregationRequest{WorkspaceId: ws, Cube: args[0], Name: args[1]}))
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(cmd.OutOrStdout(), res.Msg)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), res.Msg.Message)
			return err
		}),
	}
}

// filterOps are the short forms of --filter, longest first so ">=" isn't read as ">".
var filterOps = []struct{ sym, op string }{
	{"!=", "not_equals"},
	{">=", "gte"},
	{"<=", "lte"},
	{"!~", "not_contains"},
	{"^=", "starts_with"},
	{"=", "equals"},
	{">", "gt"},
	{"<", "lt"},
	{"~", "contains"},
}

// parseFilter reads member=a,b · member!=a · member>5 · member~text · member^=prefix · member:operator:v1,v2
// · member:set.
func parseFilter(s string) (*v1.CubeFilter, error) {
	best, at := -1, len(s)
	for i, f := range filterOps {
		if j := strings.Index(s, f.sym); j > 0 && (j < at || (j == at && len(f.sym) > len(filterOps[best].sym))) {
			best, at = i, j
		}
	}
	if colon := strings.Index(s, ":"); colon > 0 && colon < at {
		parts := strings.SplitN(s, ":", 3)
		f := &v1.CubeFilter{Member: parts[0], Operator: parts[1]}
		if len(parts) == 3 && parts[2] != "" {
			f.Values = strings.Split(parts[2], ",")
		}
		return f, nil
	}
	if best < 0 {
		return nil, usageError("--filter %q: write member=value, member!=value, member>value, member~text or member:operator:values", s)
	}
	op := filterOps[best]
	member, value := s[:at], s[at+len(op.sym):]
	values := []string{value}
	if op.op == "equals" || op.op == "not_equals" {
		values = strings.Split(value, ",")
	}
	return &v1.CubeFilter{Member: strings.TrimSpace(member), Operator: op.op, Values: values}, nil
}

// parseTimeDim reads member:granularity, member:granularity:from..to or member::from..to.
func parseTimeDim(s string) (*v1.CubeTimeDimension, error) {
	parts := strings.SplitN(s, ":", 3)
	t := &v1.CubeTimeDimension{Dimension: parts[0]}
	if len(parts) > 1 {
		t.Granularity = parts[1]
	}
	if len(parts) == 3 {
		from, to, ok := strings.Cut(parts[2], "..")
		if !ok {
			return nil, usageError("--time %q: the date range is from..to (2026-01-01..2026-03-31)", s)
		}
		t.DateRange = []string{from, to}
	}
	if t.Granularity == "" && len(t.DateRange) == 0 {
		return nil, usageError("--time %q: give a granularity (member:month) or a range (member::2026-01-01..2026-03-31)", s)
	}
	return t, nil
}

func (a *app) cubeQueryCmd() *cobra.Command {
	var measures, dims, times, filters, segments, order []string
	var limit int64
	var showSQL bool
	var file string
	cmd := &cobra.Command{
		Use:   "query [flags]",
		Short: "Query cubes by measures and dimensions",
		Long: "Query cubes: pick measures (-m) by dimensions (-d) and time dimensions (-t member:granularity),\n" +
			"filtered (--filter) and ordered (--order). The query compiles to SQL (--sql shows it, with the\n" +
			"filter values as parameters) and runs like `query run`; a pre-aggregation serves it when one\n" +
			"covers it. --from-json reads a whole query (as a cube cell keeps it).\n\n" +
			"Filters: member=a,b  member!=a  member>10  member>=10  member<10  member<=10  member~text\n" +
			"         member!~text  member^=prefix  member:set  member:not_set  member:in_date_range:2026-01-01,2026-01-31\n\n" +
			"Panels (cubes with a panel: block) have an entity and a year dimension, and their measures take a\n" +
			"modifier after a colon. Per row, by year (needs -d CUBE.year): yoy (change in %), diff, index(1990),\n" +
			"rank (among entities, per year), share_of(measure) (no year needed). One row per entity: cagr(2015,2025),\n" +
			"peak, peak_year, first_year_above(10), years_between(1,10). Year filters apply after the modifiers;\n" +
			"per-row and per-entity modifiers go in separate queries. Quote modifiers with parentheses in the shell.\n\n" +
			"A panel with entities: registry resolves names through the entity registry: entity is the code, with\n" +
			"entity_name, entity_kind and group dimensions. Summing over several entities keeps only countries\n" +
			"(a note on stderr says so) unless the query groups or filters by entity_kind.",
		Example: "  workbench cubes query -m orders.revenue -d customers.country\n" +
			"  workbench cubes query -m orders.count -t orders.created_at:month --filter orders.status=paid,shipped\n" +
			"  workbench cubes query -m orders.revenue -t orders.created_at:day:2026-01-01..2026-01-31 --order orders.revenue:desc -n 10\n" +
			"  workbench cubes query --from-json query.json --sql\n" +
			"  workbench cubes query -m ei.co2:yoy -d ei.entity -d ei.year --filter 'ei.year>=2000'\n" +
			"  workbench cubes query -m 'ei.co2:cagr(2015,2025)' -d ei.entity --order 'ei.co2:cagr(2015,2025):desc'\n" +
			"  workbench cubes query -m ei.co2 -d ei.year --filter ei.group=sea6",
		Args: cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			req := &v1.CompileCubeQueryRequest{}
			if file != "" {
				src, err := readText(cmd, nil, file)
				if err != nil {
					return err
				}
				if len(measures)+len(dims)+len(times)+len(filters)+len(segments)+len(order) > 0 {
					return usageError("give the query either with --from-json or with flags, not both")
				}
				req.Query = &v1.CompileCubeQueryRequest_Json{Json: src}
			} else {
				q := &v1.CubeQuery{Measures: measures, Dimensions: dims, Segments: segments}
				for _, t := range times {
					td, err := parseTimeDim(t)
					if err != nil {
						return err
					}
					q.TimeDimensions = append(q.TimeDimensions, td)
				}
				for _, f := range filters {
					cf, err := parseFilter(f)
					if err != nil {
						return err
					}
					q.Filters = append(q.Filters, cf)
				}
				for _, o := range order {
					member, desc := parseOrder(o)
					q.Order = append(q.Order, &v1.CubeOrder{Member: member, Desc: desc})
				}
				if len(q.Measures) == 0 && len(q.Dimensions) == 0 && len(q.TimeDimensions) == 0 {
					return usageError("pick at least one measure (-m) or dimension (-d, -t)")
				}
				req.Query = &v1.CompileCubeQueryRequest_CubeQuery{CubeQuery: q}
			}
			ws, err := a.workspaceID(ctx)
			if err != nil {
				return err
			}
			req.WorkspaceId = ws
			res, err := a.clients().cubes.CompileCubeQuery(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			c := res.Msg
			if showSQL {
				if a.json {
					return printJSON(cmd.OutOrStdout(), c)
				}
				return writeCompiled(cmd.OutOrStdout(), c)
			}
			if c.PreAggregation != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "served from pre-aggregation %s (built %s)\n", *c.PreAggregation, fmtTime(c.RefreshedAt))
			}
			for _, n := range c.Notes {
				fmt.Fprintln(cmd.ErrOrStderr(), "note: "+n)
			}
			return a.runQuery(ctx, cmd, &v1.RunQueryRequest{WorkspaceId: ws, Sql: c.Sql, Params: c.Params}, limit)
		}),
	}
	f := cmd.Flags()
	f.StringArrayVarP(&measures, "measure", "m", nil, "measure as cube.member, on a panel with a modifier: cube.member:yoy (repeatable)")
	f.StringArrayVarP(&dims, "dimension", "d", nil, "dimension as cube.member (repeatable)")
	f.StringArrayVarP(&times, "time", "t", nil, "time dimension: cube.member:granularity[:from..to] (hour, day, week, month, quarter, year)")
	f.StringArrayVar(&filters, "filter", nil, "filter, e.g. orders.status=paid (repeatable; see above)")
	f.StringArrayVar(&segments, "segment", nil, "segment as cube.member (repeatable)")
	f.StringArrayVar(&order, "order", nil, "order by a selected member: member[:asc|:desc] (repeatable)")
	f.Int64VarP(&limit, "limit", "n", defaultLimit, "rows to return (at most 500 unless --json)")
	f.BoolVar(&showSQL, "sql", false, "print the compiled SQL and its parameters instead of running it")
	f.StringVar(&file, "from-json", "", "read the whole query as JSON from a file (- for stdin)")
	return cmd
}

// parseOrder reads member, member:asc or member:desc; a member may itself have a colon (ei.co2:yoy).
func parseOrder(s string) (string, bool) {
	if i := strings.LastIndex(s, ":"); i >= 0 {
		switch s[i+1:] {
		case "asc":
			return s[:i], false
		case "desc":
			return s[:i], true
		}
	}
	return s, false
}

func writeCompiled(w io.Writer, c *v1.CompileCubeQueryResponse) error {
	var sb strings.Builder
	sb.WriteString(c.Sql)
	sb.WriteString("\n")
	if len(c.Params) > 0 {
		keys := make([]string, 0, len(c.Params))
		for k := range c.Params {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		sb.WriteString("\nparameters:\n")
		for _, k := range keys {
			v, _ := json.Marshal(c.Params[k])
			fmt.Fprintf(&sb, "  %s = %s\n", k, v)
		}
	}
	if c.PreAggregation != nil {
		fmt.Fprintf(&sb, "\nserved from pre-aggregation %s (built %s)\n", *c.PreAggregation, fmtTime(c.RefreshedAt))
	}
	for _, n := range c.Notes {
		fmt.Fprintf(&sb, "\nnote: %s\n", n)
	}
	_, err := io.WriteString(w, sb.String())
	return err
}
