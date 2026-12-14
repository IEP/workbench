package assistant

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/query"
)

// Tools are what the assistant may do. Every query is read-only (and rolled back), whatever the
// caller's own role: the assistant reads and proposes; people decide what changes.
type Tools struct {
	queries *query.Service
	catalog *analysis.Catalog
}

// NewTools is the assistant's tool set over the query service and the catalog.
func NewTools(queries *query.Service, catalog *analysis.Catalog) *Tools {
	return &Tools{queries: queries, catalog: catalog}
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
	return []ToolSpec{
		{
			Name:        "list_tables",
			Description: "List the workspace's tables, views and analyses with row counts and columns.",
		},
		{
			Name:        "describe_table",
			Description: "Columns and types, row count, where the data came from (import or analysis SQL) and what uses it.",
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
				"a short markdown note of findings, or a chart: kind chart with the SQL as content adds that query " +
				"and a chart of its result. Chart columns are checked against the query's result.",
			Properties: []Property{
				{Name: "kind", Schema: prop("string", "sql, markdown or chart")},
				{Name: "content", Schema: prop("string", "The SQL or markdown (chart: the SQL whose result is plotted)")},
				{Name: "title", Schema: prop("string", "One line saying what it is")},
				{Name: "chart_type", Schema: prop("string", "chart: "+notebook.ChartTypesHelp+" (default bar)")},
				{Name: "x", Schema: prop("string", "chart: column for the x axis (default: the first column)")},
				{Name: "y", Schema: map[string]any{
					"type": "array", "description": "chart: value columns (default: the first numeric column)",
					"items": map[string]any{"type": "string"},
				}},
			},
			Required: []string{"kind", "content"},
		},
	}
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
		return t.queries.RunText(ctx, access, "SELECT * FROM "+duck.Ident(name), clamp(intArg(in, "limit", 5), 1, 20), nil)
	case "run_query":
		sql, err := text(in, "sql")
		if err != nil {
			return "", err
		}
		return t.queries.RunText(ctx, access, sql, clamp(intArg(in, "limit", 50), 1, 200), nil)
	case "propose_cell":
		return t.propose(ctx, access, in, sink)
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
	for _, c := range info.Columns {
		fmt.Fprintf(&sb, "  %s %s\n", c.Name, c.Type)
	}
	if info.IsSource {
		fmt.Fprintf(&sb, "Imported from: %s\n", info.Source.Origin.String)
	}
	if info.IsAnalysis {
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
	if kind != "sql" && kind != "markdown" && kind != "chart" {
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
	p.Chart = Chart{Type: spec.Type, X: spec.X, Y: spec.Y}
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

// intArg is an integer argument (numbers or numeric strings), def when missing or not a number.
func intArg(in map[string]any, field string, def int) int {
	switch v := in[field].(type) {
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

func clamp(v, lo, hi int) int { return max(lo, min(hi, v)) }
