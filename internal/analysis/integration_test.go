package analysis

import (
	"slices"
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

func wantKind(t *testing.T, err error, kind apperr.Kind, contains string) {
	t.Helper()
	if err == nil || apperr.KindOf(err) != kind || !strings.Contains(err.Error(), contains) {
		t.Fatalf("want kind %d containing %q, got %v", kind, contains, err)
	}
}

func TestJoinOfTwoAnalysesShowsLineageAndGuardsRenameAndDelete(t *testing.T) {
	e := setup(t)
	e.paste(t, "orders", "region VARCHAR, amount BIGINT", "('North', 10), ('North', 20), ('South', 5)")
	e.paste(t, "goals", "region VARCHAR, target BIGINT", "('North', 25), ('South', 10)")
	byRegion := e.create(t, "by_region", "SELECT region, sum(amount) AS total FROM orders GROUP BY region;", entities.MaterializeView)
	goal := e.create(t, "goal", "SELECT region, target FROM goals", entities.MaterializeTable)
	e.create(t, "vs_goal", "WITH g AS (SELECT * FROM goal) SELECT b.region, b.total - g.target AS gap FROM by_region b JOIN g USING (region) ORDER BY region",
		entities.MaterializeView)
	if byRegion.SQL != "SELECT region, sum(amount) AS total FROM orders GROUP BY region" {
		t.Fatalf("stored SQL %q", byRegion.SQL)
	}
	const gaps = "North\t5\nSouth\t-5"
	if got := e.rows(t, "SELECT * FROM vs_goal"); got != gaps {
		t.Fatalf("vs_goal: %q", got)
	}

	l, err := e.catalog.Lineage(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	for _, edge := range []LineageEdge{{"orders", "by_region"}, {"goals", "goal"}, {"by_region", "vs_goal"}, {"goal", "vs_goal"}} {
		if !slices.Contains(l.Edges, edge) {
			t.Errorf("edge %v missing from %v", edge, l.Edges)
		}
	}
	if len(l.Edges) != 4 {
		t.Errorf("edges %v (a pasted source has no external origin)", l.Edges)
	}
	node := func(id string) LineageNode {
		i := slices.IndexFunc(l.Nodes, func(n LineageNode) bool { return n.ID == id })
		if i < 0 {
			t.Fatalf("no node %s", id)
		}
		return l.Nodes[i]
	}
	if n := node("orders"); n.Kind != "source" {
		t.Errorf("orders: %+v", n)
	}
	if n := node("goal"); n.Kind != "analysis" || n.Detail != "table" {
		t.Errorf("goal: %+v", n)
	}

	tbl, err := e.catalog.Describe(e.ctx, e.access, "by_region")
	if err != nil {
		t.Fatal(err)
	}
	if tbl.Kind != KindAnalysis || !slices.Equal(tbl.DependsOn, []string{"orders"}) || !slices.Equal(tbl.UsedBy, []string{"vs_goal"}) ||
		len(tbl.Columns) != 2 || tbl.Columns[0].Name != "region" || tbl.Columns[1].Name != "total" {
		t.Fatalf("by_region: %+v", tbl)
	}

	// Loops are refused before any DDL.
	_, err = e.analyses.Update(e.ctx, e.access, byRegion.ID, null.StringFrom("SELECT region, gap AS total FROM vs_goal"), "")
	wantKind(t, err, apperr.KindInvalid, "by_region → vs_goal → by_region")

	// Renaming or deleting something that's used is refused with the dependents named.
	_, err = e.analyses.Rename(e.ctx, e.access, byRegion.ID, "regional")
	wantKind(t, err, apperr.KindConflict, "vs_goal")
	_, err = e.catalog.Delete(e.ctx, e.access, "orders", false)
	wantKind(t, err, apperr.KindConflict, "'orders' is used by by_region, vs_goal. Delete those too")

	// Changing a column a dependent uses warns.
	saved, err := e.analyses.Update(e.ctx, e.access, byRegion.ID, null.StringFrom("SELECT region, sum(amount) AS sum_amount FROM orders GROUP BY region"), "")
	if err != nil || len(saved.Warnings) != 1 || !strings.HasPrefix(saved.Warnings[0], "'vs_goal' no longer works: ") {
		t.Fatalf("update: %v %v", saved.Warnings, err)
	}
	saved, err = e.analyses.Update(e.ctx, e.access, byRegion.ID, null.StringFrom("SELECT region, sum(amount) AS total FROM orders GROUP BY region"), "")
	if err != nil || len(saved.Warnings) != 0 {
		t.Fatalf("update back: %v %v", saved.Warnings, err)
	}

	// Table analyses: switching to a view and back keeps working; refresh re-runs.
	saved, err = e.analyses.Update(e.ctx, e.access, goal.ID, null.String{}, entities.MaterializeView)
	if err != nil || saved.Analysis.Materialization != entities.MaterializeView {
		t.Fatalf("to view: %+v %v", saved.Analysis, err)
	}
	saved, err = e.analyses.Update(e.ctx, e.access, goal.ID, null.String{}, entities.MaterializeTable)
	if err != nil || saved.Analysis.Materialization != entities.MaterializeTable {
		t.Fatalf("to table: %+v %v", saved.Analysis, err)
	}
	refreshed, err := e.analyses.Refresh(e.ctx, e.access, goal.ID)
	if err != nil || !refreshed.RefreshedAt.Valid {
		t.Fatalf("refresh: %+v %v", refreshed, err)
	}
	if got := e.rows(t, "SELECT * FROM vs_goal"); got != gaps {
		t.Fatalf("vs_goal after swaps: %q", got)
	}
	_, err = e.analyses.Refresh(e.ctx, e.access, byRegion.ID)
	wantKind(t, err, apperr.KindInvalid, "Views are always current")
	if got := e.rows(t, "SELECT count(*) FROM duckdb_tables() WHERE suffix(table_name, '__refresh')"); got != "0" {
		t.Fatalf("leftover temporary tables: %s", got)
	}

	// Cascade drops everything downstream, deepest first.
	dropped, err := e.catalog.Delete(e.ctx, e.access, "orders", true)
	if err != nil || !slices.Equal(dropped, []string{"vs_goal", "by_region", "orders"}) {
		t.Fatalf("cascade: %v %v", dropped, err)
	}
	all, _ := e.analyses.List(e.ctx, e.access)
	if len(all) != 1 || all[0].Name != "goal" {
		t.Fatalf("analyses left: %+v", all)
	}
	if _, err := e.sources.ByTable(e.ctx, e.access.WorkspaceID(), "orders"); err == nil {
		t.Fatal("orders import record kept")
	}
	_, err = e.catalog.Delete(e.ctx, e.access, "orders", true)
	wantKind(t, err, apperr.KindNotFound, "No table named 'orders'")
}

func TestNamesAreCheckedBeforeAnyDDL(t *testing.T) {
	e := setup(t)
	e.paste(t, "inventory", "sku VARCHAR, qty BIGINT", "('a', 1), ('b', 2)")
	e.sql(t, "CREATE VIEW raw_view AS SELECT 1")
	for _, c := range []struct {
		name, sql string
		kind      apperr.Kind
		contains  string
	}{
		// CREATE OR REPLACE VIEW would silently replace the imported table; the name is refused instead.
		{"inventory", "SELECT 1", apperr.KindConflict, "Something named 'inventory' already exists"},
		{"raw_view", "SELECT 1", apperr.KindConflict, "already exists"},
		{"x__REFRESH", "SELECT 1", apperr.KindInvalid, "reserved"},
		{"bad name", "SELECT 1", apperr.KindInvalid, "Use letters, digits and _"},
		{" ", "SELECT 1", apperr.KindInvalid, "name is required"},
		{"empty", " ; ", apperr.KindInvalid, "sql is required"},
		{"wipe", "DROP TABLE inventory", apperr.KindInvalid, "The SQL doesn't work as an analysis"},
		{"sys", "SELECT table_name FROM information_schema.tables", apperr.KindInvalid, "this workspace (found information_schema.tables)"},
		{"two", "SELECT 1; SELECT 2", apperr.KindInvalid, "The SQL doesn't work as an analysis"},
		{"dml", "WITH d AS (DELETE FROM inventory RETURNING *) SELECT * FROM d", apperr.KindInvalid, "can't change data"},
		{"ghost", "SELECT * FROM no_such_table", apperr.KindInvalid, "The SQL doesn't work as an analysis"},
		{"cell", "SELECT 1", apperr.KindNotFound, "Cell not found"},
	} {
		in := NewAnalysis{Name: c.name, SQL: c.sql}
		if c.name == "cell" {
			in.CellID = null.IntFrom(424242)
		}
		_, err := e.analyses.Create(e.ctx, e.access, in)
		wantKind(t, err, c.kind, c.contains)
	}
	if got := e.rows(t, "SELECT count(*) FROM inventory"); got != "2" {
		t.Fatalf("inventory rows: %s", got)
	}
}

func TestConstantLookupAnalysis(t *testing.T) {
	e := setup(t)
	// A SELECT without FROM reads no table at all.
	e.create(t, "quarter_goals", "SELECT 'Q1' AS quarter, 100 AS goal UNION ALL SELECT 'Q2', 120", entities.MaterializeView)
	if got := e.rows(t, "SELECT * FROM quarter_goals ORDER BY quarter"); got != "Q1\t100\nQ2\t120" {
		t.Fatalf("rows %q", got)
	}
	tbl, err := e.catalog.Describe(e.ctx, e.access, "quarter_goals")
	if err != nil || len(tbl.DependsOn) != 0 {
		t.Fatalf("%+v %v", tbl, err)
	}
	if _, err := e.catalog.RequireNewName(e.ctx, e.access, "quarter_goals"); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("an import over an analysis: %v", err)
	}
}

func TestNotebookCellPublishesAnalysisAndRenameWorksWhenUnused(t *testing.T) {
	e := setup(t)
	e.paste(t, "visits", "page VARCHAR, n BIGINT", "('home', 3), ('about', 1)")
	now := entities.Now()
	nb, err := e.books.Create(e.ctx, entities.Notebook{WorkspaceID: e.access.WorkspaceID(), Title: "Traffic", CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	cell, err := e.cells.Create(e.ctx, entities.Cell{
		NotebookID: nb, Kind: entities.CellSQL, Content: "SELECT page FROM visits WHERE n > 1;",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// No SQL: the cell's is used.
	saved, err := e.analyses.Create(e.ctx, e.access, NewAnalysis{Name: "busy_pages", CellID: null.IntFrom(cell)})
	if err != nil {
		t.Fatal(err)
	}
	a := saved.Analysis
	c, ok, err := e.analyses.LinkedCell(e.ctx, a.ID)
	if err != nil || !ok || c.ID != cell || c.NotebookID != nb || a.SQL != "SELECT page FROM visits WHERE n > 1" {
		t.Fatalf("linked cell %+v %v %v; sql %q", c, ok, err, a.SQL)
	}

	renamed, err := e.analyses.Rename(e.ctx, e.access, a.ID, "popular")
	if err != nil || renamed.Name != "popular" {
		t.Fatalf("rename: %+v %v", renamed, err)
	}
	if got := e.rows(t, "SELECT * FROM popular"); got != "home" {
		t.Fatalf("popular: %q", got)
	}
	_, err = e.catalog.Describe(e.ctx, e.access, "busy_pages")
	wantKind(t, err, apperr.KindNotFound, "No table named 'busy_pages'")
	got, err := e.analyses.ByName(e.ctx, e.access, " popular ")
	if err != nil || got.ID != a.ID {
		t.Fatalf("by name: %+v %v", got, err)
	}
}

func TestViewAnalysesWithPlaceholdersAreTableMacros(t *testing.T) {
	e := setup(t)
	e.paste(t, "par_sales", "region VARCHAR, amount BIGINT", "('North', 10), ('South', 5), ('North', 7)")
	const sql = "SELECT region, amount FROM par_sales WHERE region = {region:VARCHAR} ORDER BY amount"
	_, err := e.analyses.Create(e.ctx, e.access, NewAnalysis{Name: "par_table", SQL: sql, Materialization: entities.MaterializeTable})
	wantKind(t, err, apperr.KindInvalid, "A table analysis can't use query parameters ({region})")

	e.create(t, "par_view", sql, entities.MaterializeView)
	// DuckDB lists no columns for a macro; the catalog describes a call with typed NULLs.
	tbl, err := e.catalog.Describe(e.ctx, e.access, "par_view")
	if err != nil {
		t.Fatal(err)
	}
	if len(tbl.Columns) != 2 || tbl.Columns[0].Name != "region" || tbl.Columns[1].Name != "amount" ||
		Params(tbl.Analysis.SQL)["region"] != "VARCHAR" || tbl.Engine != EngineMacro || tbl.Kind != KindAnalysis || !slices.Equal(tbl.DependsOn, []string{"par_sales"}) {
		t.Fatalf("par_view: %+v", tbl)
	}
	// The parameter doesn't shadow the column of the same name.
	if got := e.rowsWith(t, "SELECT sum(amount) FROM par_view({r:VARCHAR})", map[string]string{"r": "North"}); got != "17" {
		t.Fatalf("read with values: %q", got)
	}
	// An analysis built on it records the dependency, for lineage and the delete guard.
	e.create(t, "par_north", "SELECT * FROM par_view('North')", entities.MaterializeTable)
	north, err := e.catalog.Describe(e.ctx, e.access, "par_north")
	if err != nil || !slices.Equal(north.DependsOn, []string{"par_view"}) {
		t.Fatalf("par_north: %+v %v", north, err)
	}
	_, err = e.profiler.Profile(e.ctx, e.access, "par_view")
	wantKind(t, err, apperr.KindInvalid, "parameterized view (region)")
}

func TestProfile(t *testing.T) {
	e := setup(t)
	e.sql(t, `CREATE TABLE prof (s VARCHAR, n INTEGER, f DOUBLE, a UTINYINT[], "odd name" DATE)`,
		"INSERT INTO prof VALUES ('x', 1, 0.5, [1], '2026-01-01'), ('x', NULL, 1.5, [], '2026-01-02'), "+
			"('y', 3, 2.5, [2, 3], '2026-01-03'), ('x', 4, 3.5, [1], '2026-01-04')")
	p, err := e.profiler.Profile(e.ctx, e.access, "prof")
	if err != nil {
		t.Fatal(err)
	}
	if p.Rows != 4 || p.Sampled || len(p.Columns) != 5 || p.Columns[4].Name != "odd name" {
		t.Fatalf("profile %+v", p)
	}
	s, n, f, a, d := p.Columns[0], p.Columns[1], p.Columns[2], p.Columns[3], p.Columns[4]
	// String: most common values with counts; no quartiles.
	if s.Distinct != 2 || s.Top[0] != (ValueCount{"x", 3}) || s.Quartiles != nil {
		t.Errorf("s: %+v", s)
	}
	// Nullable number: nulls counted, quartiles over the rest.
	if n.Nulls != 1 || n.Min.String != "1" || n.Max.String != "4" || len(n.Quartiles) != 3 {
		t.Errorf("n: %+v", n)
	}
	// Float: no "most common" (every value is its own).
	if f.Top != nil {
		t.Errorf("f: %+v", f)
	}
	// Array: only nulls and distinct.
	if a.Min.Valid || a.Distinct != 3 {
		t.Errorf("a: %+v", a)
	}
	if d.Min.String != "2026-01-01" {
		t.Errorf("date: %+v", d)
	}
	_, err = e.profiler.Profile(e.ctx, e.access, "nope")
	wantKind(t, err, apperr.KindNotFound, "No table named 'nope'")
}
