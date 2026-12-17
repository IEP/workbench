package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/checks"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/registry"
	"github.com/IEP/workbench/internal/search"
)

// Tools are what the assistant may do. Every query is read-only (and rolled back), whatever the
// caller's own role: the assistant reads and proposes; people decide what changes.
type Tools struct {
	queries *query.Service
	catalog *analysis.Catalog
	// Nil: no cube tools.
	cubes *cube.Service
	// Nil: macros aren't listed.
	macros *analysis.MacroLibrary
	// Nil: no search_workspace.
	search *search.Service
	// Nil: lineage leaves out failing checks.
	checks *checks.Service
	// Nil: no entities tool.
	registry *registry.Service
}

// NewTools is the assistant's tool set over the query service, the catalog, the cubes, the workspace's
// macros, its search, its data checks and its entity registry.
func NewTools(queries *query.Service, catalog *analysis.Catalog, cubes *cube.Service, macros *analysis.MacroLibrary,
	search *search.Service, checks *checks.Service, registry *registry.Service,
) *Tools {
	return &Tools{queries: queries, catalog: catalog, cubes: cubes, macros: macros, search: search, checks: checks, registry: registry}
}

var _ toolRunner = (*Tools)(nil)

const maxToolOutput = 12_000

// toolInputError is a problem with the model's arguments: its text goes back to the model as a tool
// error.
type toolInputError struct{ msg string }

func (e *toolInputError) Error() string { return e.msg }

// badInput is a toolInputError with a formatted message.
func badInput(format string, args ...any) error {
	return &toolInputError{msg: fmt.Sprintf(format, args...)}
}

func prop(typ, description string) map[string]any {
	return map[string]any{"type": typ, "description": description}
}

// Specs describes every tool to the model, in the order they're offered.
func (t *Tools) Specs() []ToolSpec {
	specs := []ToolSpec{
		{
			Name:        "list_tables",
			Description: "List the workspace's tables, views and analyses with row counts, columns and notes, and its macros (shared SQL functions).",
		},
		{
			Name:        "describe_table",
			Description: "Columns and types, notes on the table and its columns (caveats, units, summing rules), row count, where the data came from (import or analysis SQL) and what uses it.",
			Properties:  []Property{{Name: "table", Schema: prop("string", "Table name")}},
			Required:    []string{"table"},
		},
		{
			Name:        "sample_rows",
			Description: "A few rows of a table, to see what values look like.",
			Properties: []Property{
				{Name: "table", Schema: prop("string", "Table name")},
				{Name: "limit", Schema: prop("integer", "Rows to return, 1-20 (default 5)")},
			},
			Required: []string{"table"},
		},
		{
			Name: "run_query",
			Description: "Run a read-only SELECT (DuckDB SQL) in this workspace and get the first rows as TSV with a header. " +
				"Use DuckDB functions and syntax; one statement.",
			Properties: []Property{
				{Name: "sql", Schema: prop("string", "The SELECT to run")},
				{Name: "limit", Schema: prop("integer", "Rows to return, 1-200 (default 50)")},
			},
			Required: []string{"sql"},
		},
		{
			Name: "propose_cell",
			Description: "Offer a notebook cell to the user (they decide whether to add it). Use for a finished, useful SQL query, " +
				"a short markdown note of findings, a chart (kind chart with the SQL as content adds that query " +
				"and a chart of its result; chart columns are checked against the query's result), or a cube query " +
				"(kind cube with the query_cube query as JSON content).",
			Properties: []Property{
				{Name: "kind", Schema: prop("string", "sql, markdown, chart or cube")},
				{Name: "content", Schema: prop("string", "The SQL or markdown (chart: the SQL whose result is plotted; cube: the cube query as JSON)")},
				{Name: "title", Schema: prop("string", "One line saying what it is")},
				{Name: "chart_type", Schema: prop("string", "chart: "+notebook.ChartTypesHelp+" (default bar)")},
				{Name: "x", Schema: prop("string", "chart: column for the x axis (default: the first column)")},
				{Name: "y", Schema: map[string]any{
					"type": "array", "description": "chart: value columns (default: the first numeric column)",
					"items": map[string]any{"type": "string"},
				}},
				{Name: "x_label", Schema: prop("string", "chart: x axis title (default none)")},
				{Name: "y_label", Schema: prop("string", "chart: y axis title (default none)")},
				{Name: "labels", Schema: map[string]any{
					"type": "object", "description": "chart: display names for value columns, by y column, e.g. {\"rev_usd\": \"Revenue (USD)\"}",
					"additionalProperties": map[string]any{"type": "string"},
				}},
			},
			Required: []string{"kind", "content"},
		},
		{
			Name: "lineage",
			Description: "What a table, analysis or cube reads (upstream) and what reads it (downstream), each with its kind, " +
				"whether it is certified (reuse it) or deprecated (don't build on it), broken reads and failing data checks, " +
				"plus the notebook cells that mention it. Name a cube as cube:name when a table has the same name.",
			Properties: []Property{
				{Name: "name", Schema: prop("string", "Table, analysis or cube name")},
				{Name: "direction", Schema: prop("string", "upstream, downstream or both (default both)")},
				{Name: "depth", Schema: prop("integer", "Steps to follow, 1-10 (default 3)")},
			},
			Required: []string{"name"},
		},
	}
	if t.search != nil {
		specs = append(specs, ToolSpec{
			Name: "search_workspace",
			Description: "Search the workspace's notebooks and cells, analyses, cubes, macros, entities, and table and column " +
				"names and notes for text (case-insensitive; every word must appear; quote a phrase). One line per hit: " +
				"kind, name, where, and the matching line. Use it to find existing analyses and cube measures before writing SQL.",
			Properties: []Property{
				{Name: "query", Schema: prop("string", "Words to find, at least 3 characters; 'quoted text' is one phrase")},
				{Name: "limit", Schema: prop("integer", "Hits to return, 1-50 (default 20)")},
			},
			Required: []string{"query"},
		})
	}
	if t.registry != nil {
		specs = append(specs, ToolSpec{
			Name: "entities",
			Description: "The workspace's entity registry (countries, regions, aggregates by code): resolve a name, alias or code " +
				"to its code, kind and groups, or list a group's members with their years. Registry panels filter " +
				"cube.entity by code and cube.group by group name. With no arguments: counts and the groups.",
			Properties: []Property{
				{Name: "query", Schema: prop("string", "A name, alias or code (Viet Nam, VNM); matches containing it too")},
				{Name: "group", Schema: prop("string", "A group name (eu, asean): list its members")},
			},
		})
	}
	if t.cubes == nil {
		return specs
	}
	strs := func(description string) map[string]any {
		return map[string]any{"type": "array", "description": description, "items": map[string]any{"type": "string"}}
	}
	return append(specs,
		ToolSpec{
			Name: "list_cubes",
			Description: "The workspace's cubes: agreed metric definitions (measures) and the dimensions they can be broken down by. " +
				"Members are named cube.member. Panels (entity × year × measure data) have entity and year dimensions, and their " +
				"measures take modifiers in query_cube (cube.member:yoy). describe_cube has one cube in full.",
		},
		ToolSpec{
			Name: "describe_cube",
			Description: "One cube in full: every dimension, measure and segment with its title, description, type, unit and " +
				"format; whether a measure is additive; a panel's entity and year dimensions, its registry or kind column " +
				"and the modifiers its measures take; its joins and pre-aggregations. Use it to pick measures by meaning.",
			Properties: []Property{{Name: "cube", Schema: prop("string", "Cube name")}},
			Required:   []string{"cube"},
		},
		ToolSpec{
			Name: "query_cube",
			Description: "Query cubes by measures and dimensions; get the first rows as TSV with a header. " +
				"Prefer it over hand-written SQL for metrics a cube defines. A panel's measures take a modifier after a colon " +
				"instead of hand-written window functions: per row, by year (needs the panel's year dimension): " +
				"yoy (change in %), diff, index(1990), rank (among entities, per year; needs entity), share_of(cube.measure) " +
				"(no year needed); one row per entity: cagr(2015,2025), peak, peak_year, first_year_above(10), years_between(1,10). " +
				"Year filters apply after the modifiers. Per-row and per-entity modifiers can't share a query, and per-entity " +
				"ones can't sit next to plain measures. Order by a modified measure by its full name.",
			Properties: []Property{
				{Name: "measures", Schema: strs("Measures, as cube.member; on a panel optionally with a modifier: cube.member:yoy")},
				{Name: "dimensions", Schema: strs("Dimensions to group by, as cube.member")},
				{Name: "time_dimensions", Schema: map[string]any{
					"type": "array", "description": "Time dimensions: group by a granularity and/or filter to a date range",
					"items": map[string]any{"type": "object", "properties": map[string]any{
						"dimension":   prop("string", "cube.member of type time"),
						"granularity": prop("string", "hour, day, week, month, quarter or year (omit to only filter)"),
						"date_range":  strs("[from, to], both included: dates like 2026-01-31"),
					}, "required": []string{"dimension"}},
				}},
				{Name: "filters", Schema: map[string]any{
					"type": "array", "description": "Filters on dimensions (WHERE) or measures (HAVING)",
					"items": map[string]any{"type": "object", "properties": map[string]any{
						"member":   prop("string", "cube.member"),
						"operator": prop("string", strings.Join(cube.Operators, ", ")),
						"values":   strs("Values (none for set, not_set)"),
					}, "required": []string{"member", "operator"}},
				}},
				{Name: "segments", Schema: strs("Segments (named filters), as cube.member")},
				{Name: "order", Schema: map[string]any{
					"type": "array", "description": "Order by selected members (a time dimension with granularity: cube.member.granularity)",
					"items": map[string]any{"type": "object", "properties": map[string]any{
						"member": prop("string", "A selected member"), "desc": prop("boolean", "Descending"),
					}, "required": []string{"member"}},
				}},
				{Name: "limit", Schema: prop("integer", "Rows to return, 1-200 (default 50)")},
			},
		},
	)
}

// Run runs one call and returns what the model sees. Problems with the call or its SQL become tool
// errors; only infrastructure failures are returned as errors.
func (t *Tools) Run(ctx context.Context, access entities.WorkspaceAccess, call ToolCall, sink Sink) (ToolOutput, error) {
	if call.Input == nil {
		return ToolOutput{Call: call, Content: "INVALID_JSON: the arguments weren't a complete JSON object; send the call again.", Error: true}, nil
	}
	readOnly := access
	readOnly.Role = entities.RoleViewer
	out, err := t.run(ctx, readOnly, call, sink)
	if err == nil {
		if len(out) > maxToolOutput {
			out = strings.ToValidUTF8(out[:maxToolOutput], "") + "\n… (truncated)"
		}
		return ToolOutput{Call: call, Content: out}, nil
	}
	var de *duck.Error
	if errors.As(err, &de) {
		msg := de.FirstLine()
		if msg == "" {
			msg = "Query failed"
		}
		return ToolOutput{Call: call, Content: de.Kind + " error: " + msg, Error: true}, nil
	}
	if e, ok := apperr.As(err); ok {
		return ToolOutput{Call: call, Content: e.Msg, Error: true}, nil
	}
	var bad *toolInputError
	if errors.As(err, &bad) {
		return ToolOutput{Call: call, Content: bad.msg, Error: true}, nil
	}
	return ToolOutput{}, err
}

func (t *Tools) run(ctx context.Context, access entities.WorkspaceAccess, call ToolCall, sink Sink) (string, error) {
	in := call.Input
	switch call.Name {
	case "list_tables":
		return t.listTables(ctx, access)
	case "describe_table":
		name, err := text(in, "table")
		if err != nil {
			return "", err
		}
		return t.describe(ctx, access, name)
	case "sample_rows":
		name, err := text(in, "table")
		if err != nil {
			return "", err
		}
		if err := t.requireTable(ctx, access, name); err != nil {
			return "", err
		}
		return t.queries.RunText(ctx, access, "SELECT * FROM "+duck.Ident(name), clamp(limitArg(in, 5), 20), nil)
	case "run_query":
		sql, err := text(in, "sql")
		if err != nil {
			return "", err
		}
		return t.queries.RunText(ctx, access, sql, clamp(limitArg(in, 50), 200), nil)
	case "propose_cell":
		return t.propose(ctx, access, in, sink)
	case "lineage":
		return t.lineage(ctx, access, in)
	case "search_workspace":
		if t.search != nil {
			return t.searchWorkspace(ctx, access, in)
		}
	case "entities":
		if t.registry != nil {
			return t.entityLookup(ctx, access, in)
		}
	case "describe_cube":
		if t.cubes != nil {
			return t.describeCube(ctx, access, in)
		}
	case "list_cubes":
		if t.cubes != nil {
			return t.listCubes(ctx, access)
		}
	case "query_cube":
		if t.cubes != nil {
			return t.queryCube(ctx, access, in, sink)
		}
	}
	return "", badInput("Unknown tool %s", call.Name)
}

// listTables is one line per table: name [kind, rows]: columns.
func (t *Tools) listTables(ctx context.Context, access entities.WorkspaceAccess) (string, error) {
	tables, err := t.catalog.List(ctx, access)
	if err != nil {
		return "", err
	}
	if len(tables) == 0 {
		return "The workspace has no tables yet.", nil
	}
	var sb strings.Builder
	for _, tb := range tables {
		rows := "rows unknown"
		if tb.Rows.Valid {
			rows = strconv.FormatInt(tb.Rows.Int64, 10) + " rows"
		}
		cols := make([]string, len(tb.Columns))
		for i, c := range tb.Columns {
			cols[i] = c.Name + " " + c.Type
		}
		if tb.Engine == analysis.EngineMacro {
			cols = []string{"(parameterized: describe_table shows how to call it)"}
		}
		fmt.Fprintf(&sb, "%s [%s, %s]: %s\n", tb.Name, tb.Kind, rows, strings.Join(cols, ", "))
		if tb.Description != "" {
			fmt.Fprintf(&sb, "  note: %s\n", oneLine(tb.Description))
		}
		if n := notedColumns(tb.Columns); n > 0 {
			fmt.Fprintf(&sb, "  %d column notes: describe_table shows them\n", n)
		}
	}
	if t.macros == nil {
		return sb.String(), nil
	}
	macros, err := t.macros.List(ctx, access)
	if err != nil || len(macros) == 0 {
		return sb.String(), err
	}
	sb.WriteString("\nMacros (the workspace's shared functions: call them in SQL rather than writing the formula again):\n")
	for _, m := range macros {
		calls := make([]string, len(m.Signatures))
		for i, s := range m.Signatures {
			calls[i] = m.Name + "(" + strings.Join(s.Params, ", ") + ") = " + s.Definition
		}
		fmt.Fprintf(&sb, "%s\n", strings.Join(calls, "; "))
		if m.Description != "" {
			fmt.Fprintf(&sb, "  note: %s\n", oneLine(m.Description))
		}
	}
	return sb.String(), nil
}

// describe is a table's columns, size, origin and dependents.
func (t *Tools) describe(ctx context.Context, access entities.WorkspaceAccess, name string) (string, error) {
	if err := t.requireTable(ctx, access, name); err != nil {
		return "", err
	}
	info, err := t.catalog.Describe(ctx, access, name)
	if err != nil {
		return "", err
	}
	rows := "rows unknown"
	if info.Rows.Valid {
		rows = strconv.FormatInt(info.Rows.Int64, 10) + " rows"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s (%s, %s)\n", info.Name, info.Kind, rows)
	if info.Description != "" {
		fmt.Fprintf(&sb, "Note: %s\n", oneLine(info.Description))
	}
	for _, c := range info.Columns {
		if c.Description != "" {
			fmt.Fprintf(&sb, "  %s %s  -- note: %s\n", c.Name, c.Type, oneLine(c.Description))
		} else {
			fmt.Fprintf(&sb, "  %s %s\n", c.Name, c.Type)
		}
	}
	if info.IsSource {
		fmt.Fprintf(&sb, "Imported from: %s\n", info.Source.Origin.String)
	}
	if info.IsAnalysis {
		switch tr := info.Analysis.Trust; tr.Status {
		case entities.StatusCertified:
			sb.WriteString("Certified by a workspace owner: prefer it over building the same numbers again.\n")
		case entities.StatusDeprecated:
			sb.WriteString("Deprecated: don't build new queries on it")
			if tr.Note.Valid {
				sb.WriteString(" (" + tr.Note.String + ")")
			}
			sb.WriteString(".\n")
		}
		fmt.Fprintf(&sb, "Analysis SQL: %s\n", info.Analysis.SQL)
		if params := query.Placeholders(info.Analysis.SQL); len(params) > 0 {
			args := make([]string, len(params))
			for i, p := range params {
				args[i] = "<" + p.Name + " " + p.Type + ">"
			}
			fmt.Fprintf(&sb, "Parameterized analysis (a table macro): read it as SELECT * FROM %s(%s), arguments in this order; "+
				"a plain SELECT * FROM %s fails.\n", info.Name, strings.Join(args, ", "), info.Name)
		}
	}
	if len(info.UsedBy) > 0 {
		fmt.Fprintf(&sb, "Used by: %s\n", strings.Join(info.UsedBy, ", "))
	}
	return sb.String(), nil
}

func (t *Tools) requireTable(ctx context.Context, access entities.WorkspaceAccess, name string) error {
	engine, err := t.catalog.Engine(ctx, access, name)
	if err != nil {
		return err
	}
	if engine == "" {
		return badInput("No table named '%s'. Call list_tables.", name)
	}
	return nil
}

func (t *Tools) propose(ctx context.Context, access entities.WorkspaceAccess, in map[string]any, sink Sink) (string, error) {
	kind, err := text(in, "kind")
	if err != nil {
		return "", err
	}
	kind = strings.ToLower(kind)
	if kind != "sql" && kind != "markdown" && kind != "chart" && (kind != "cube" || t.cubes == nil) {
		return "", badInput("kind must be sql, markdown or chart")
	}
	content, err := text(in, "content")
	if err != nil {
		return "", err
	}
	p := Proposal{Kind: kind, Content: content}
	if v, ok := in["title"]; ok && v != nil {
		p.Title.SetValid(stringOf(v))
	}
	if kind == "cube" {
		q, err := cube.ParseQuery(content)
		if err != nil {
			return "", badInput("%s", err)
		}
		if _, err := t.cubes.Compile(ctx, access, q); err != nil {
			return "", err
		}
		p.Content = q.JSON()
		sink.Proposal(p)
		return "Shown to the user as a cube query cell with an 'Add to notebook' button.", nil
	}
	if kind != "chart" {
		sink.Proposal(p)
		return "Shown to the user with an 'Add to notebook' button.", nil
	}
	var y []string
	switch ys := in["y"].(type) {
	case []any:
		for _, v := range ys {
			y = append(y, stringOf(v))
		}
	case string: // models sometimes send one name
		y = append(y, ys)
	}
	cols, err := notebook.Columns(ctx, t.queries, access, "The query", content, nil)
	if err != nil {
		return "", err
	}
	spec, err := notebook.ResolveChart("The query", cols, optString(in, "chart_type"), optString(in, "x"), y)
	if err != nil {
		return "", err
	}
	patch := notebook.LabelsPatch{Series: map[string]string{}}
	if v := optString(in, "x_label"); v != "" {
		patch.X = null.StringFrom(v)
	}
	if v := optString(in, "y_label"); v != "" {
		patch.Y = null.StringFrom(v)
	}
	if m, ok := in["labels"].(map[string]any); ok {
		for col, v := range m {
			patch.Series[col] = stringOf(v)
		}
	}
	if spec, err = spec.WithLabels(notebook.ChartLabels{}, patch); err != nil {
		return "", err
	}
	p.Chart = Chart{Type: spec.Type, X: spec.X, Y: spec.Y, XLabel: spec.Labels.X, YLabel: spec.Labels.Y}
	if len(spec.Labels.Series) > 0 {
		p.Chart.Labels = spec.Labels.Series
	}
	sink.Proposal(p)
	return fmt.Sprintf("Shown to the user as a query plus a %s chart (x = %s, y = %s) with an 'Add to notebook' button.",
		spec.Type, spec.X, strings.Join(spec.Y, ", ")), nil
}

// text is a required, non-blank string argument.
func text(in map[string]any, field string) (string, error) {
	s, ok := in[field].(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", badInput("'%s' is required", field)
	}
	return s, nil
}

func optString(in map[string]any, field string) string {
	if v, ok := in[field]; ok && v != nil {
		return stringOf(v)
	}
	return ""
}

func stringOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// limitArg is the "limit" argument (a number or numeric string), def when missing or not a number.
func limitArg(in map[string]any, def int) int {
	switch v := in["limit"].(type) {
	case float64:
		if math.IsNaN(v) {
			return def
		}
		return int(math.Max(math.MinInt32, math.Min(math.MaxInt32, v)))
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

// clamp keeps v within 1 and hi.
func clamp(v, hi int) int { return max(1, min(hi, v)) }

// HasCubes reports whether the workspace has a cube to ask (one whose YAML still validates).
func (t *Tools) HasCubes(ctx context.Context, access entities.WorkspaceAccess) (bool, error) {
	if t.cubes == nil {
		return false, nil
	}
	all, err := t.cubes.List(ctx, access)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(all, func(in cube.Info) bool { return in.Model.Name != "" }), nil
}

// listCubes describes each cube: its members with their types and descriptions.
func (t *Tools) listCubes(ctx context.Context, access entities.WorkspaceAccess) (string, error) {
	all, err := t.cubes.List(ctx, access)
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "The workspace has no cubes. Use the tables (list_tables) instead.", nil
	}
	var sb strings.Builder
	for _, in := range all {
		m := in.Model
		if m.Name == "" {
			continue // its YAML no longer validates
		}
		fmt.Fprintf(&sb, "cube %s", m.Name)
		if m.Title != "" {
			fmt.Fprintf(&sb, " (%s)", m.Title)
		}
		if m.Description != "" {
			fmt.Fprintf(&sb, ": %s", oneLine(m.Description))
		}
		sb.WriteString("\n")
		if len(m.Joins) > 0 {
			names := make([]string, len(m.Joins))
			for i, j := range m.Joins {
				names[i] = j.Name
			}
			fmt.Fprintf(&sb, "  joins (its dimensions can be used with this cube's measures): %s\n", strings.Join(names, ", "))
		}
		if m.Panel.Defined() {
			fmt.Fprintf(&sb, "  panel: one value per %s.entity and %s.year; its measures take modifiers (%s.<measure>:yoy), "+
				"and unlisted measure values are reachable by their slug (\"Wind generation\" → %s.wind_generation)\n", m.Name, m.Name, m.Name, m.Name)
		}
		for _, d := range m.Dimensions {
			fmt.Fprintf(&sb, "  dimension %s.%s %s%s\n", m.Name, d.Name, d.Type, describeMember(d.Title, d.Description))
		}
		for _, x := range m.Measures {
			unit := ""
			if x.Unit != "" {
				unit = " [" + x.Unit + "]"
			}
			if x.Panel.NonAdditive {
				unit += " (not additive: group by entity or filter to one)"
			}
			fmt.Fprintf(&sb, "  measure %s.%s (%s)%s%s\n", m.Name, x.Name, x.Type, unit, describeMember(x.Title, x.Description))
		}
		for _, s := range m.Segments {
			fmt.Fprintf(&sb, "  segment %s.%s%s\n", m.Name, s.Name, describeMember(s.Title, s.Description))
		}
	}
	sb.WriteString("describe_cube shows a cube in full: units, formats, joins, a panel's entities and modifiers.\n")
	return sb.String(), nil
}

func describeMember(title, description string) string {
	out := ""
	if title != "" {
		out += " \"" + title + "\""
	}
	if description != "" {
		out += ": " + oneLine(description)
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// notedColumns counts the columns that have a note.
func notedColumns(cols []analysis.Column) int {
	n := 0
	for _, c := range cols {
		if c.Description != "" {
			n++
		}
	}
	return n
}

// queryCube compiles the query and runs it read-only.
func (t *Tools) queryCube(ctx context.Context, access entities.WorkspaceAccess, in map[string]any, sink Sink) (string, error) {
	limit := clamp(limitArg(in, 50), 200)
	args := maps.Clone(in)
	delete(args, "limit")
	raw, err := json.Marshal(args)
	if err != nil {
		return "", badInput("the query isn't valid JSON")
	}
	q, err := cube.ParseQuery(string(raw))
	if err != nil {
		return "", badInput("%s", err)
	}
	c, err := t.cubes.Compile(ctx, access, q)
	if err != nil {
		return "", err
	}
	rows, err := t.queries.RunText(ctx, access, c.SQL, limit, c.Params)
	if err != nil {
		return "", err
	}
	ran := q
	ran.Limit = int64(limit)
	sink.CubeQuery(ran.JSON())
	var sb strings.Builder
	// First, so a long result's truncation can't cut them.
	for _, n := range c.Notes {
		fmt.Fprintf(&sb, "Note: %s\n", n)
	}
	sb.WriteString(rows)
	if c.PreAggregation != "" {
		fmt.Fprintf(&sb, "\n(served from pre-aggregation %s, built %s)", c.PreAggregation, c.RefreshedAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(&sb, "\nThe query that ran, as JSON: %s", q.JSON())
	return sb.String(), nil
}
