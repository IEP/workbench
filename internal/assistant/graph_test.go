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
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/checks"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/registry"
	"github.com/IEP/workbench/internal/search"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

const graphPanel = `name: ei
sql_table: ei_series
panel:
  entity: country
  time: year
  measure: sheet
  value: value
  entities: registry
  measures:
    co2: { from: "CO2 from Energy", unit: Mt, description: "Energy CO2 emissions" }
    ci:  { from: "Carbon intensity", additive: false }
`

// TestGraphTools runs search_workspace, lineage, describe_cube, entities and query_cube's notes on a real
// workspace: a source with a failing check, a certified and a deprecated analysis over it, a cube with
// the source's name, a notebook cell reading the certified one, and a registry panel.
func TestGraphTools(t *testing.T) {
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
	checkRepo := store.NewCheckRepo(db)
	chk := checks.NewService(checkRepo, analyses, sources, catalog, engine, auth.NewSecretBox(cfg, log), cfg, nil, log)
	t.Cleanup(chk.Close)
	catalog.Track(checkRepo)
	notebooks := notebook.NewService(db.Tx(), store.NewNotebookRepo(db), store.NewCellRepo(db), store.NewRevisionRepo(db),
		store.NewFolderRepo(db), users)
	queries := query.NewService(engine, cfg)
	tools := NewTools(queries, catalog, cubes, nil, search.NewService(store.NewSearchIndex(db), catalog), chk, reg)

	owner := entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner}
	sql := func(stmts ...string) {
		t.Helper()
		for _, s := range stmts {
			if _, err := queries.RunSmall(ctx, owner, s, nil); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
	}
	sql("CREATE TABLE sales AS SELECT * FROM (VALUES ('North', 10), (NULL, 5)) v(region, amount)",
		"CREATE TABLE ei_series (country VARCHAR, year INTEGER, sheet VARCHAR, value DOUBLE)",
		`INSERT INTO ei_series VALUES ('Viet Nam', 2019, 'CO2 from Energy', 10), ('Viet Nam', 2020, 'CO2 from Energy', 11),
		  ('Germany', 2020, 'CO2 from Energy', 90), ('Total World', 2020, 'CO2 from Energy', 950)`)
	if _, err := sources.Create(ctx, entities.DataSource{
		WorkspaceID: ws.ID, TableName: "sales", Kind: "paste", Origin: null.StringFrom("pasted"), CreatedAt: entities.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	save := func(name, sql string, status entities.AnalysisStatus, note string) {
		t.Helper()
		s, err := an.Create(ctx, owner, analysis.NewAnalysis{Name: name, SQL: sql})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := an.SetStatus(ctx, owner, s.Analysis.ID, status, note); err != nil {
			t.Fatal(err)
		}
	}
	save("sales_by_region", "SELECT region, sum(amount) AS total FROM sales GROUP BY region", entities.StatusCertified, "")
	save("old_sales_totals", "SELECT sum(amount) AS total FROM sales", entities.StatusDeprecated, "use sales_by_region")
	if _, err := chk.Add(ctx, owner, entities.DataCheck{
		Table: "sales", Kind: entities.CheckNotNull, Params: entities.CheckParams{Columns: []string{"region"}}, Severity: entities.SeverityError,
	}); err != nil {
		t.Fatal(err)
	}
	nb, err := notebooks.Create(ctx, owner, "Quarterly report", null.Int{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := notebooks.AddCell(ctx, owner, nb.ID, notebook.NewCell{Kind: entities.CellSQL, Content: "SELECT * FROM sales_by_region"}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Seed(ctx, owner); err != nil {
		t.Fatal(err)
	}
	for _, y := range []string{
		"name: sales\nsql_table: sales\ndimensions:\n  - {name: region, sql: region, type: string}\nmeasures:\n  - {name: revenue, sql: amount, type: sum}\n",
		graphPanel,
	} {
		if _, err := cubes.Create(ctx, owner, y); err != nil {
			t.Fatal(err)
		}
	}
	wait, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := cubes.Wait(wait); err != nil {
		t.Fatal(err)
	}

	viewer := owner
	viewer.Role = entities.RoleViewer
	run := func(name string, input map[string]any) ToolOutput {
		t.Helper()
		out, err := tools.Run(ctx, viewer, ToolCall{Name: name, Input: input}, &events{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	has := func(what string, out ToolOutput, wants ...string) {
		t.Helper()
		if out.Error {
			t.Fatalf("%s: error %q", what, out.Content)
		}
		for _, w := range wants {
			if !strings.Contains(out.Content, w) {
				t.Errorf("%s: no %q in\n%s", what, w, out.Content)
			}
		}
	}
	refused := func(what string, out ToolOutput, want string) {
		t.Helper()
		if !out.Error || !strings.Contains(out.Content, want) {
			t.Errorf("%s: %+v, want an error with %q", what, out, want)
		}
	}

	{ // search_workspace
		has("sales", run("search_workspace", map[string]any{"query": "sales"}),
			"kind\tname\twhere\tmatch\n",
			"analysis\tsales_by_region\tanalysis, certified: reuse it\t",
			"analysis\told_sales_totals\tanalysis, DEPRECATED: don't build on it\t",
			"cell\t", `notebook "Quarterly report" cell 1 (sql)`+"\tSELECT * FROM sales_by_region",
			"cube\tsales\tcube\t",
			"table\told_sales_totals\ttable, DEPRECATED: don't build on it\t")
		has("entity", run("search_workspace", map[string]any{"query": "Viet Nam"}), "entity\t")
		has("nothing", run("search_workspace", map[string]any{"query": "zebra"}), "Nothing in the workspace matches 'zebra'.")
		refused("no query", run("search_workspace", map[string]any{}), "'query' is required")
		refused("short", run("search_workspace", map[string]any{"query": "ab"}), "at least 3 characters")
	}

	{ // lineage
		out := run("lineage", map[string]any{"name": "SALES"})
		has("sales", out,
			"sales (source, pasted, 2 rows); failing check: ",
			"fails (error)",
			"(A cube is also named sales: lineage cube:sales shows it.)",
			"Upstream (what it reads): nothing",
			"  sales_by_region (analysis, view) CERTIFIED: reuse it",
			"  old_sales_totals (analysis, view) DEPRECATED: don't build on it",
			"  sales (cube)",
			"Notebook cells mentioning sales (text match):\n  notebook \"Quarterly report\" cell 1 (sql)")
		has("cube", run("lineage", map[string]any{"name": "cube:sales", "direction": "upstream"}),
			"sales (cube)\nUpstream (what it reads):\n  sales (source, pasted, 2 rows); failing check:")
		if strings.Contains(run("lineage", map[string]any{"name": "sales", "direction": "upstream"}).Content, "Downstream") {
			t.Error("upstream only shows downstream")
		}
		has("depth", run("lineage", map[string]any{"name": "sales_by_region", "depth": 1.0}),
			"sales_by_region (analysis, view) CERTIFIED", "Upstream (what it reads):\n  sales (source")
		refused("direction", run("lineage", map[string]any{"name": "sales", "direction": "sideways"}), "direction must be upstream, downstream or both")
		refused("unknown", run("lineage", map[string]any{"name": "nope"}), "Nothing named 'nope'")
		refused("no name", run("lineage", map[string]any{}), "'name' is required")
	}

	{ // describe_cube
		out := run("describe_cube", map[string]any{"cube": "EI"})
		has("ei", out,
			"cube ei\n",
			"Entities resolve through the workspace's entity registry: ei.entity is the registry code",
			"  yoy: change from the previous year, in %\n",
			"  cagr: compound annual growth between two years, in %: cagr(2015,2025) (one row per entity)\n",
			"  ei.group (string) \"Group\"",
			`  ei.co2 (sum; unit Mt; rows whose measure is "CO2 from Energy") "CO2 from Energy": Energy CO2 emissions`,
			"  ei.ci (max; not additive: group by entity or filter to one;")
		// No SQL: the mode for viewers offers it.
		if strings.Contains(out.Content, "ei_series") || strings.Contains(out.Content, "__entity") {
			t.Errorf("describe_cube shows SQL:\n%s", out.Content)
		}
		has("plain", run("describe_cube", map[string]any{"cube": "sales"}), "  sales.revenue (sum)", "  sales.region (string)")
		refused("unknown", run("describe_cube", map[string]any{"cube": "nope"}), "No cube named 'nope'. Call list_cubes.")
		has("list_cubes points at it", run("list_cubes", map[string]any{}), "describe_cube shows a cube in full")
	}

	{ // entities
		has("summary", run("entities", map[string]any{}), " entities (", "Groups:\n", "  eu", "Pass query")
		out := run("entities", map[string]any{"query": "viet nam"})
		has("alias", out, "VNM Vietnam (country)", "filter cube.entity by code")
		if !strings.HasPrefix(out.Content, "VNM ") {
			t.Errorf("exact match not first:\n%s", out.Content)
		}
		has("group", run("entities", map[string]any{"group": "EU"}), "group eu", "  DEU Germany (country)", "filter cube.group equals eu")
		has("group and query", run("entities", map[string]any{"group": "eu", "query": "united kingdom"}), "1 members matching", "GBR United Kingdom (country) ")
		has("no match", run("entities", map[string]any{"query": "Atlantis"}), "No entity matches 'Atlantis'.")
		refused("unknown group", run("entities", map[string]any{"group": "nope"}), "No group named 'nope'. Groups: ")
	}

	{ // query_cube passes on the guard's notes
		out := run("query_cube", map[string]any{"measures": []any{"ei.co2"}, "dimensions": []any{"ei.year"}, "order": []any{map[string]any{"member": "ei.year"}}})
		has("notes", out, "ei.year\tei.co2\n2019\t10.0\n2020\t101.0\n")
		if !strings.HasPrefix(out.Content, "Note: ei is added up over countries only") {
			t.Errorf("notes not first:\n%s", out.Content)
		}
		if out := run("query_cube", map[string]any{"measures": []any{"ei.co2"}, "dimensions": []any{"ei.entity"}}); strings.Contains(out.Content, "Note:") {
			t.Errorf("per-entity query has notes:\n%s", out.Content)
		}
	}
}
