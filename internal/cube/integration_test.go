package cube

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/registry"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

type noImports struct{}

func (noImports) RefreshSource(context.Context, entities.WorkspaceAccess, int64) (entities.DataSource, error) {
	return entities.DataSource{}, apperr.Invalid("no imports here")
}

type env struct {
	ctx      context.Context
	access   entities.WorkspaceAccess
	viewer   entities.WorkspaceAccess
	queries  *query.Service
	catalog  *analysis.Catalog
	analyses *analysis.Service
	cubes    *Service
	registry *registry.Service
}

func setup(t *testing.T) env {
	t.Helper()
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
	uid, err := users.Create(ctx, entities.User{Username: "kim", DisplayName: "Kim", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wss := workspace.NewService(db.Tx(), workspaces, users, engine, log)
	ws, err := wss.CreateFor(ctx, uid, "Test")
	if err != nil {
		t.Fatal(err)
	}
	sources, analyses, cubes := store.NewDataSourceRepo(db), store.NewAnalysisRepo(db), store.NewCubeRepo(db)
	catalog := analysis.NewCatalog(engine, sources, analyses, cubes, store.NewTableNoteRepo(db), store.NewReferenceRepo(db))
	deps := analysis.NewDependencies(engine)
	an := analysis.NewService(engine, cfg, deps, catalog, db.Tx(), analyses, sources, store.NewCellRepo(db), workspace.NewTableLocks())
	r := refresh.NewRefresher(an, analyses, sources, users, wss, noImports{}, db.Tx(), log)
	t.Cleanup(func() { _ = r.Wait(context.Background()) })
	access := entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner}
	viewer := access
	viewer.Role = entities.RoleViewer
	reg := registry.NewService(engine, catalog, store.NewEntityRepo(db), db.Tx())
	svc := NewService(cubes, analyses, an, catalog, deps, r, db.Tx(), reg)
	t.Cleanup(func() { _ = svc.Stop(context.Background()) })
	return env{
		ctx: ctx, access: access, viewer: viewer, queries: query.NewService(engine, cfg), catalog: catalog, analyses: an,
		cubes: svc, registry: reg,
	}
}

// settle waits for background pre-aggregation builds.
func (e env) settle(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
	defer cancel()
	if err := e.cubes.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func (e env) sql(t *testing.T, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := e.queries.RunSmall(e.ctx, e.access, s, nil); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// run compiles q and runs it as access; returns the rows as TSV and the pre-aggregation used.
func (e env) run(t *testing.T, access entities.WorkspaceAccess, q Query) (string, string) {
	t.Helper()
	c, err := e.cubes.Compile(e.ctx, access, q)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	res, err := e.queries.RunSmall(e.ctx, access, c.SQL, c.Params)
	if err != nil {
		t.Fatalf("run %s: %v", c.SQL, err)
	}
	cells, err := res.Strings()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, row := range cells {
		vals := make([]string, len(row))
		for j, c := range row {
			vals[j] = "NULL"
			if c.Valid {
				vals[j] = c.Text
			}
		}
		lines = append(lines, strings.Join(vals, "\t"))
	}
	return strings.Join(lines, "\n"), c.PreAggregation
}

const (
	itCustomers = `name: customers
sql_table: people
dimensions:
  - {name: id, sql: id, type: number, primary_key: true}
  - {name: country, sql: country, type: string}
measures:
  - {name: count, type: count}
`
	itOrders = `name: orders
sql_table: orders
joins:
  - {name: customers, relationship: many_to_one, sql: "{CUBE}.customer_id = {customers}.id"}
dimensions:
  - {name: status, sql: status, type: string}
  - {name: created_at, sql: created_at, type: time}
measures:
  - {name: count, type: count}
  - {name: revenue, sql: amount, type: sum}
  - {name: avg_amount, sql: amount, type: avg}
  - {name: aov, type: number, sql: "{revenue} / NULLIF({count}, 0)"}
segments:
  - {name: paid, sql: "{CUBE}.status = 'paid'"}
pre_aggregations:
  - name: daily
    measures: [count, revenue, avg_amount]
    dimensions: [status, customers.country]
    time_dimension: created_at
    granularity: day
`
)

func seed(t *testing.T, e env) {
	t.Helper()
	e.sql(t,
		"CREATE TABLE people (id INTEGER, country VARCHAR)",
		"INSERT INTO people VALUES (1, 'NL'), (2, 'DE'), (3, 'NL')",
		"CREATE TABLE orders (id INTEGER, customer_id INTEGER, status VARCHAR, amount DECIMAL(10,2), created_at TIMESTAMP)",
		`INSERT INTO orders VALUES
		  (1, 1, 'paid', 10, '2026-01-03 10:00'), (2, 2, 'paid', 20, '2026-01-20 11:00'),
		  (3, 3, 'refunded', 5, '2026-02-01 09:00'), (4, 1, 'paid', 40, '2026-02-15 12:00'),
		  (5, 2, 'paid', 25, '2026-03-30 23:00')`,
	)
}

func TestCubesEndToEnd(t *testing.T) {
	e := setup(t)
	seed(t, e)
	if _, err := e.cubes.Create(e.ctx, e.access, itCustomers); err != nil {
		t.Fatal(err)
	}
	saved, err := e.cubes.Create(e.ctx, e.access, itOrders)
	if err != nil {
		t.Fatal(err)
	}
	// Saved at once; the pre-aggregation builds in the background, and until then queries use the tables.
	if len(saved.Info.Rollups) != 1 {
		t.Fatalf("rollups: %+v", saved.Info.Rollups)
	}
	e.settle(t)
	saved.Info, err = e.cubes.Get(e.ctx, e.access, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Info.Rollups[0].Ready || saved.Info.Building || saved.Info.Cube.BuildError.Valid {
		t.Fatalf("rollup not built: %+v", saved.Info)
	}
	// Its pre-aggregation joins customers' table, so the cube reads people too.
	if strings.Join(saved.Info.Cube.DependsOn, ",") != "orders,people" {
		t.Fatalf("depends on %v", saved.Info.Cube.DependsOn)
	}

	// Served from the rollup and from the raw tables, the answers agree.
	q := Query{
		Measures:       []string{"orders.count", "orders.revenue", "orders.avg_amount", "orders.aov"},
		Dimensions:     []string{"customers.country"},
		TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", Granularity: "month"}},
		Order:          []Order{{Member: "orders.created_at.month"}, {Member: "customers.country"}},
	}
	fromRollup, used := e.run(t, e.access, q)
	if used != "orders.daily" {
		t.Fatalf("expected the rollup, got %q", used)
	}
	q.Segments = nil
	raw, err := Compile(mustSchema(t, itCustomers, itOrders), q, Options{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.queries.RunSmall(e.ctx, e.access, raw.SQL, raw.Params)
	if err != nil {
		t.Fatal(err)
	}
	if got := tsvOf(t, res); got != fromRollup {
		t.Fatalf("rollup:\n%s\nraw:\n%s", fromRollup, got)
	}

	// Filters bind values; a viewer may query.
	got, _ := e.run(t, e.viewer, Query{
		Measures: []string{"orders.revenue"},
		Filters:  []Filter{{Member: "customers.country", Operator: OpEquals, Values: []string{"NL"}}},
		Segments: []string{"orders.paid"},
	})
	if got != "50.00" {
		t.Fatalf("NL paid revenue = %q", got)
	}
	got, _ = e.run(t, e.viewer, Query{
		Measures:       []string{"orders.count"},
		TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", DateRange: []string{"2026-01-01", "2026-01-31"}}},
	})
	if got != "2" {
		t.Fatalf("January count = %q", got)
	}

	// Viewers can't change cubes.
	if _, err := e.cubes.Create(e.ctx, e.viewer, strings.ReplaceAll(itCustomers, "customers", "c2")); apperr.KindOf(err) != apperr.KindForbidden {
		t.Fatalf("viewer create: %v", err)
	}
	// The rollup is the cube's: not changed or dropped directly.
	a, ok, _ := e.analyses.FindByName(e.ctx, e.access, "orders__daily")
	if !ok {
		t.Fatal("no rollup analysis")
	}
	if _, err := e.analyses.Rename(e.ctx, e.access, a.ID, "x"); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("rename rollup: %v", err)
	}
	if _, err := e.catalog.Delete(e.ctx, e.access, "orders__daily", true); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("delete rollup: %v", err)
	}
	// Tables cubes read can't be dropped or renamed from under them.
	if _, err := e.catalog.Delete(e.ctx, e.access, "people", true); err == nil || !strings.Contains(err.Error(), "cube") {
		t.Fatalf("delete people: %v", err)
	}
	// A cube used by another can't be deleted; refresh works.
	if _, err := e.cubes.Delete(e.ctx, e.access, "customers"); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("delete customers: %v", err)
	}
	if _, err := e.cubes.Refresh(e.ctx, e.access, "orders", "daily"); err != nil {
		t.Fatal(err)
	}
}

func TestPreAggregationBuildFailureIsRecorded(t *testing.T) {
	e := setup(t)
	seed(t, e)
	// A user table already has the pre-aggregation's name: the build fails, the cube is still saved.
	e.sql(t, "CREATE TABLE customers__by_country (x INTEGER)")
	y := itCustomers + "pre_aggregations:\n  - {name: by_country, measures: [count], dimensions: [country]}\n"
	if _, err := e.cubes.Create(e.ctx, e.access, y); err != nil {
		t.Fatal(err)
	}
	e.settle(t)
	in, err := e.cubes.Get(e.ctx, e.access, "customers")
	if err != nil {
		t.Fatal(err)
	}
	if !in.Cube.BuildError.Valid || !strings.Contains(in.Cube.BuildError.String, "by_country") || in.Rollups[0].Ready {
		t.Fatalf("build error not recorded: %+v", in)
	}
	got, used := e.run(t, e.access, Query{Measures: []string{"customers.count"}})
	if got != "3" || used != "" {
		t.Fatalf("raw fallback: %q %q", got, used)
	}
	// Once the name is free, a refresh builds it.
	e.sql(t, "DROP TABLE customers__by_country")
	if _, err := e.cubes.Refresh(e.ctx, e.access, "customers", "by_country"); err != nil {
		t.Fatal(err)
	}
	e.settle(t)
	if in, _ = e.cubes.Get(e.ctx, e.access, "customers"); !in.Rollups[0].Ready || in.Cube.BuildError.Valid {
		t.Fatalf("not rebuilt: %+v", in)
	}
}

func TestCubeUpdateAndDelete(t *testing.T) {
	e := setup(t)
	seed(t, e)
	for _, y := range []string{itCustomers, itOrders} {
		if _, err := e.cubes.Create(e.ctx, e.access, y); err != nil {
			t.Fatal(err)
		}
	}
	e.settle(t)
	// A bad column is reported on its line.
	bad := strings.Replace(itOrders, "{name: status, sql: status", "{name: status, sql: statuss", 1)
	v, err := e.cubes.Validate(e.ctx, e.access, bad, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Problems) == 0 || v.Problems[0].Line != 6 || !strings.Contains(v.Problems[0].Message, "statuss") {
		t.Fatalf("problems: %v", v.Problems)
	}
	// Renaming through the YAML is refused.
	if _, err := e.cubes.Update(e.ctx, e.access, "orders", strings.Replace(itOrders, "name: orders", "name: orders2", 1)); err == nil {
		t.Fatal("renamed")
	}
	// Removing a dimension another cube uses is refused.
	if _, err := e.cubes.Update(e.ctx, e.access, "customers", strings.Replace(itCustomers, "  - {name: country, sql: country, type: string}\n", "", 1)); err == nil {
		t.Fatal("broke orders' pre-aggregation")
	}
	// Dropping the pre-aggregation drops its table.
	noRollup, _, _ := strings.Cut(itOrders, "pre_aggregations:")
	if _, err := e.cubes.Update(e.ctx, e.access, "orders", noRollup); err != nil {
		t.Fatal(err)
	}
	e.settle(t)
	if _, ok, _ := e.analyses.FindByName(e.ctx, e.access, "orders__daily"); ok {
		t.Fatal("rollup analysis kept")
	}
	if _, err := e.cubes.Delete(e.ctx, e.access, "orders"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.cubes.Delete(e.ctx, e.access, "customers"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.catalog.Delete(e.ctx, e.access, "people", false); err != nil {
		t.Fatalf("people still guarded: %v", err)
	}
}

func mustSchema(t *testing.T, docs ...string) Schema {
	return schema(t, docs...)
}

func tsvOf(t *testing.T, res query.Result) string {
	t.Helper()
	cells, err := res.Strings()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, row := range cells {
		vals := make([]string, len(row))
		for j, c := range row {
			vals[j] = "NULL"
			if c.Valid {
				vals[j] = c.Text
			}
		}
		lines = append(lines, strings.Join(vals, "\t"))
	}
	return strings.Join(lines, "\n")
}

func TestDeleteDuringBuildLeavesNothing(t *testing.T) {
	e := setup(t)
	seed(t, e)
	for _, y := range []string{itCustomers, itOrders} {
		if _, err := e.cubes.Create(e.ctx, e.access, y); err != nil {
			t.Fatal(err)
		}
	}
	// No settle: the build may still be running.
	if _, err := e.cubes.Delete(e.ctx, e.access, "orders"); err != nil {
		t.Fatal(err)
	}
	e.settle(t)
	if _, ok, _ := e.analyses.FindByName(e.ctx, e.access, "orders__daily"); ok {
		t.Fatal("rollup analysis left behind")
	}
	if got := strings.TrimSpace(func() string {
		res, err := e.queries.RunSmall(e.ctx, e.access, "SELECT count(*) FROM duckdb_tables() WHERE table_name = 'orders__daily'", nil)
		if err != nil {
			t.Fatal(err)
		}
		return tsvOf(t, res)
	}()); got != "0" {
		t.Fatalf("rollup table left behind: %s", got)
	}
}

func TestCatalogNamesRollupOwnerAndCubeUsers(t *testing.T) {
	e := setup(t)
	seed(t, e)
	for _, y := range []string{itCustomers, itOrders} {
		if _, err := e.cubes.Create(e.ctx, e.access, y); err != nil {
			t.Fatal(err)
		}
	}
	e.settle(t)
	tables, err := e.catalog.List(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]string{}
	for _, tb := range tables {
		owners[tb.Name] = tb.Cube
	}
	if owners["orders__daily"] != "orders" || owners["orders"] != "" {
		t.Fatalf("owners %v", owners)
	}
	d, err := e.catalog.Describe(e.ctx, e.access, "people")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(d.UsedBy, ","), "cube customers") {
		t.Fatalf("people used by %v", d.UsedBy)
	}
	if d, _ = e.catalog.Describe(e.ctx, e.access, "orders__daily"); d.Cube != "orders" {
		t.Fatalf("rollup cube %q", d.Cube)
	}
}

func TestCompileDraftPreviewsUnsavedYAML(t *testing.T) {
	e := setup(t)
	seed(t, e)
	for _, y := range []string{itCustomers, itOrders} {
		if _, err := e.cubes.Create(e.ctx, e.access, y); err != nil {
			t.Fatal(err)
		}
	}
	e.settle(t)
	// An unsaved measure is previewed, read-only, and never served from the stored cube's rollup.
	draft := strings.Replace(itOrders, "  - {name: count, type: count}\n", "  - {name: count, type: count}\n  - {name: biggest, sql: amount, type: max}\n", 1)
	c, err := e.cubes.CompileDraft(e.ctx, e.viewer, draft, Query{Measures: []string{"orders.biggest", "orders.count"}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.queries.RunSmall(e.ctx, e.viewer, c.SQL, c.Params)
	if err != nil {
		t.Fatal(err)
	}
	if got := tsvOf(t, res); got != "40.00\t5" || c.PreAggregation != "" {
		t.Fatalf("draft preview %q %q", got, c.PreAggregation)
	}
	// A draft that doesn't check is refused with its problems.
	if _, err := e.cubes.CompileDraft(e.ctx, e.access, "name: orders\n", Query{Measures: []string{"orders.count"}}); err == nil {
		t.Fatal("invalid draft compiled")
	}
}
