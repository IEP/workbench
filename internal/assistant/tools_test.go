package assistant

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/registry"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

func TestToolCallsCheckedBeforeAnythingRuns(t *testing.T) {
	tools := &Tools{} // none of these calls reach the database
	ctx := context.Background()
	tests := []struct {
		name  string
		call  ToolCall
		want  string
		isErr bool
		cells int
	}{
		{"invalid json", ToolCall{Name: "run_query"}, "INVALID_JSON: the arguments weren't a complete JSON object; send the call again.", true, 0},
		{"unknown tool", ToolCall{Name: "drop_everything", Input: map[string]any{}}, "Unknown tool drop_everything", true, 0},
		{"missing sql", ToolCall{Name: "run_query", Input: map[string]any{"sql": " "}}, "'sql' is required", true, 0},
		{"missing table", ToolCall{Name: "describe_table", Input: map[string]any{"table": 3.0}}, "'table' is required", true, 0},
		{"bad kind", ToolCall{Name: "propose_cell", Input: map[string]any{"kind": "python", "content": "x"}}, "kind must be sql, markdown or chart", true, 0},
		{"no content", ToolCall{Name: "propose_cell", Input: map[string]any{"kind": "sql"}}, "'content' is required", true, 0},
		{
			"sql proposal",
			ToolCall{Name: "propose_cell", Input: map[string]any{"kind": "SQL", "content": "SELECT 1", "title": "One"}},
			"Shown to the user with an 'Add to notebook' button.", false, 1,
		},
		{
			"markdown proposal",
			ToolCall{Name: "propose_cell", Input: map[string]any{"kind": "markdown", "content": "# Notes"}},
			"Shown to the user with an 'Add to notebook' button.", false, 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := &events{}
			out, err := tools.Run(ctx, entities.WorkspaceAccess{Role: entities.RoleOwner}, tt.call, ev)
			if err != nil {
				t.Fatal(err)
			}
			if out.Content != tt.want || out.Error != tt.isErr || len(ev.prop) != tt.cells {
				t.Fatalf("got %q (error %v, %d proposals)", out.Content, out.Error, len(ev.prop))
			}
		})
	}
	ev := &events{}
	_, _ = tools.Run(ctx, entities.WorkspaceAccess{}, ToolCall{
		Name:  "propose_cell",
		Input: map[string]any{"kind": "SQL", "content": "SELECT 1", "title": "One"},
	}, ev)
	if p := ev.prop[0]; p.Kind != "sql" || p.Title.String != "One" || p.Chart.Type != "" {
		t.Fatalf("proposal: %+v", p)
	}
}

func TestIntArguments(t *testing.T) {
	tests := []struct {
		in   any
		want int
	}{{nil, 5}, {7.0, 7}, {"12", 12}, {"x", 5}, {1e300, 2147483647}}
	for _, tt := range tests {
		if got := limitArg(map[string]any{"limit": tt.in}, 5); got != tt.want {
			t.Errorf("limitArg(%v) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

// TestToolsReadOnly runs the real tools on an embedded workspace database: whatever the caller's role,
// they only read, and what a read tries to change is rolled back.
func TestToolsReadOnly(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour},
		Query:   config.Query{MaxResultRows: 1000, MaxExecutionTimeSeconds: 30, MaxExportRows: 100, MaxExportBytes: 1 << 20, WarnRows: 50},
	}
	engine := duck.New(cfg, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	id, err := store.NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "t", Name: "Test", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	queries := query.NewService(engine, cfg)
	sources := store.NewDataSourceRepo(db)
	tools := NewTools(queries, analysis.NewCatalog(engine, sources, store.NewAnalysisRepo(db), store.NewCubeRepo(db), store.NewTableNoteRepo(db), store.NewReferenceRepo(db)), nil, nil, nil, nil, nil)
	owner := entities.WorkspaceAccess{Workspace: entities.Workspace{ID: id}, Role: entities.RoleOwner}
	if _, err := queries.RunSmall(ctx, owner, "CREATE TABLE ai_orders AS SELECT * FROM (VALUES ('North', 10), ('South', 5)) v(region, amount)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sources.Create(ctx, entities.DataSource{
		WorkspaceID: id, TableName: "ai_orders", Kind: "paste",
		Origin: null.StringFrom("pasted"), Format: null.StringFrom("csv"), CreatedAt: entities.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	run := func(name string, input map[string]any) (ToolOutput, *events) {
		t.Helper()
		ev := &events{}
		out, err := tools.Run(ctx, owner, ToolCall{Name: name, Input: input}, ev)
		if err != nil {
			t.Fatal(err)
		}
		return out, ev
	}
	if out, _ := run("run_query", map[string]any{"sql": "SELECT count(*) AS n FROM ai_orders"}); out.Content != "n\n2" || out.Error {
		t.Errorf("count: %+v", out)
	}
	if out, _ := run("run_query", map[string]any{"sql": "CREATE TABLE ai_evil (x INTEGER)"}); !out.Error {
		t.Errorf("write allowed: %+v", out)
	}
	// A SELECT whose CTE deletes runs, but read-only: the delete is rolled back.
	run("run_query", map[string]any{"sql": "WITH d AS (DELETE FROM ai_orders RETURNING *) SELECT count(*) FROM d"})
	if out, _ := run("run_query", map[string]any{"sql": "SELECT count(*) AS n FROM ai_orders"}); out.Content != "n\n2" {
		t.Errorf("rows after a deleting CTE: %+v", out)
	}
	if out, _ := run("run_query", map[string]any{"sql": "SELECT nope FROM ai_orders"}); !out.Error || !strings.HasPrefix(out.Content, "Binder error: ") {
		t.Errorf("bad sql: %+v", out)
	}
	if e, _ := tools.catalog.Engine(ctx, owner, "ai_evil"); e != "" {
		t.Errorf("ai_evil exists (%s)", e)
	}
	if out, _ := run("list_tables", map[string]any{}); !strings.Contains(out.Content, "ai_orders [source, 2 rows]: region VARCHAR, amount INTEGER") {
		t.Errorf("list_tables: %q", out.Content)
	}
	if out, _ := run("sample_rows", map[string]any{"table": "ai_orders", "limit": 1.0}); !strings.HasPrefix(out.Content, "region\tamount\n") ||
		!strings.HasSuffix(out.Content, "\n… (more rows not shown)") {
		t.Errorf("sample_rows: %q", out.Content)
	}
	if out, _ := run("describe_table", map[string]any{"table": "ai_orders"}); !strings.Contains(out.Content, "  amount INTEGER") ||
		!strings.Contains(out.Content, "Imported from: pasted") {
		t.Errorf("describe_table: %q", out.Content)
	}
	if _, err := tools.catalog.SetNote(ctx, owner, "ai_orders", "", "Pasted from\nthe Q1 sheet."); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.catalog.SetNote(ctx, owner, "ai_orders", "amount", "In EUR."); err != nil {
		t.Fatal(err)
	}
	if out, _ := run("list_tables", map[string]any{}); !strings.Contains(out.Content, "\n  note: Pasted from the Q1 sheet.\n  1 column notes") {
		t.Errorf("list_tables with notes: %q", out.Content)
	}
	if out, _ := run("describe_table", map[string]any{"table": "ai_orders"}); !strings.Contains(out.Content, "Note: Pasted from the Q1 sheet.\n") ||
		!strings.Contains(out.Content, "  amount INTEGER  -- note: In EUR.\n") {
		t.Errorf("describe_table with notes: %q", out.Content)
	}
	if out, _ := run("sample_rows", map[string]any{"table": "nope"}); out.Content != "No table named 'nope'. Call list_tables." {
		t.Errorf("unknown table: %q", out.Content)
	}
	out, ev := run("propose_cell", map[string]any{
		"kind": "chart", "content": "SELECT region, sum(amount) AS total FROM ai_orders GROUP BY region;",
		"chart_type": "pie",
	})
	if out.Error || len(ev.prop) != 1 || ev.prop[0].Chart.Type != "pie" || ev.prop[0].Chart.X != "region" ||
		strings.Join(ev.prop[0].Chart.Y, ",") != "total" {
		t.Errorf("chart: %+v %+v", out, ev.prop)
	}
	if out, _ := run("propose_cell", map[string]any{"kind": "chart", "content": "SELECT region FROM ai_orders", "y": []any{"revenue"}}); !out.Error ||
		!strings.Contains(out.Content, "The query has no column revenue") {
		t.Errorf("bad chart: %+v", out)
	}
	out, ev = run("propose_cell", map[string]any{
		"kind": "chart", "content": "SELECT region, sum(amount) AS total FROM ai_orders GROUP BY region",
		"y_label": "EUR", "labels": map[string]any{"total": "Total sales"},
	})
	if c := ev.prop; out.Error || len(c) != 1 || c[0].Chart.YLabel != "EUR" || c[0].Chart.XLabel != "" || c[0].Chart.Labels["total"] != "Total sales" {
		t.Errorf("labelled chart: %+v %+v", out, ev.prop)
	}
	if out, _ := run("propose_cell", map[string]any{
		"kind": "chart", "content": "SELECT region, sum(amount) AS total FROM ai_orders GROUP BY region", "labels": map[string]any{"region": "Region"},
	}); !out.Error || !strings.Contains(out.Content, "Can't label region") {
		t.Errorf("label of an unplotted column: %+v", out)
	}
}

type noImports struct{}

func (noImports) RefreshSource(context.Context, entities.WorkspaceAccess, int64) (entities.DataSource, error) {
	return entities.DataSource{}, apperr.Invalid("no imports here")
}

// TestCubeToolsReportTheQueryThatRan: query_cube hands the normalized query, with the row limit it ran
// with, to the sink, so the person can see and re-run exactly what the answer came from.
func TestCubeToolsReportTheQueryThatRan(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60},
		Query:   config.Query{MaxResultRows: 1000, MaxExecutionTimeSeconds: 30, MaxExportRows: 100, MaxExportBytes: 1 << 20, WarnRows: 50},
	}
	log := slog.New(slog.DiscardHandler)
	engine := duck.New(cfg, log)
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users, workspaces := store.NewUserRepo(db), store.NewWorkspaceRepo(db)
	uid, err := users.Create(ctx, entities.User{Username: "kim", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wss := workspace.NewService(db.Tx(), workspaces, users, engine, log)
	ws, err := wss.CreateFor(ctx, uid, "Test")
	if err != nil {
		t.Fatal(err)
	}
	sources, analyses, cubeRepo := store.NewDataSourceRepo(db), store.NewAnalysisRepo(db), store.NewCubeRepo(db)
	catalog := analysis.NewCatalog(engine, sources, analyses, cubeRepo, store.NewTableNoteRepo(db), store.NewReferenceRepo(db))
	deps := analysis.NewDependencies(engine)
	an := analysis.NewService(engine, cfg, deps, catalog, db.Tx(), analyses, sources, store.NewCellRepo(db), workspace.NewTableLocks())
	r := refresh.NewRefresher(an, analyses, sources, users, wss, noImports{}, db.Tx(), log)
	t.Cleanup(func() { _ = r.Wait(context.Background()) })
	reg := registry.NewService(engine, catalog, store.NewEntityRepo(db), db.Tx())
	cubes := cube.NewService(cubeRepo, analyses, an, catalog, deps, r, db.Tx(), reg)
	t.Cleanup(func() { _ = cubes.Stop(context.Background()) })
	queries := query.NewService(engine, cfg)
	tools := NewTools(queries, catalog, cubes, nil, nil, nil, nil)

	owner := entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner}
	viewer := owner
	viewer.Role = entities.RoleViewer
	if has, err := tools.HasCubes(ctx, viewer); err != nil || has {
		t.Fatalf("cubes before any: %v %v", has, err)
	}
	if _, err := queries.RunSmall(ctx, owner, "CREATE TABLE orders AS SELECT * FROM (VALUES ('North', 10), ('South', 5), ('North', 1)) v(region, amount)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cubes.Create(ctx, owner, "name: orders\nsql_table: orders\ndimensions:\n  - {name: region, sql: region, type: string}\n"+
		"measures:\n  - {name: revenue, sql: amount, type: sum}\n"); err != nil {
		t.Fatal(err)
	}
	if has, err := tools.HasCubes(ctx, viewer); err != nil || !has {
		t.Fatalf("cubes: %v %v", has, err)
	}
	ev := &events{}
	out, err := tools.Run(ctx, viewer, ToolCall{Name: "query_cube", Input: map[string]any{
		"measures": []any{"orders.revenue"}, "dimensions": []any{"orders.region"},
		"order": []any{map[string]any{"member": "orders.region"}}, "limit": 7.0,
	}}, ev)
	if err != nil || out.Error || !strings.HasPrefix(out.Content, "orders.region\torders.revenue\nNorth\t11\nSouth\t5") {
		t.Fatalf("query_cube: %+v %v", out, err)
	}
	if len(ev.cube) != 1 || ev.cube[0] != `{"measures":["orders.revenue"],"dimensions":["orders.region"],"order":[{"member":"orders.region"}],"limit":7}` {
		t.Errorf("cube query: %v", ev.cube)
	}
	// A query that fails reports nothing.
	ev = &events{}
	if out, _ := tools.Run(ctx, viewer, ToolCall{Name: "query_cube", Input: map[string]any{"measures": []any{"orders.nope"}}}, ev); !out.Error || len(ev.cube) != 0 {
		t.Errorf("bad query: %+v %v", out, ev.cube)
	}
}
