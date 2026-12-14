package analysis

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

func TestDependenciesWalkTheWholeQuery(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE orders (region VARCHAR, amount BIGINT)", "CREATE TABLE goals (region VARCHAR, target BIGINT)",
		"CREATE TABLE regions (region VARCHAR)", "CREATE TABLE flags (region VARCHAR)",
		"CREATE VIEW recent AS SELECT * FROM orders")
	e.create(t, "for_region", "SELECT * FROM orders WHERE region = {r:VARCHAR}", entities.MaterializeView)
	for _, c := range []struct {
		sql       string
		tables    []string
		functions []string
	}{
		// A CTE named like nothing in the catalog isn't a table; what its body reads is.
		{"WITH g AS (SELECT * FROM goals) SELECT * FROM g", []string{"goals"}, nil},
		// A CTE shadowing a table's name, and names written in another case.
		{"WITH Orders AS (SELECT * FROM GOALS) SELECT * FROM orders", []string{"goals"}, nil},
		// Subqueries in WHERE and in the select list, joins, set operations.
		{
			"SELECT (SELECT count(*) FROM flags) AS f, o.* FROM orders o JOIN goals USING (region) " +
				"WHERE region IN (SELECT region FROM regions) UNION ALL SELECT 0, orders.* FROM orders, goals WHERE false",
			[]string{"flags", "orders", "goals", "regions"},
			nil,
		},
		// Views aren't expanded; qualified names of the workspace's own schema are its tables.
		{"SELECT * FROM main.recent", []string{"recent"}, nil},
		// Table functions; a parameterized analysis is a table dependency.
		{"SELECT * FROM range(3) r, for_region('North')", []string{"for_region"}, []string{"range"}},
		{"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 3) SELECT * FROM n", nil, nil},
	} {
		f, err := e.deps.Of(e.ctx, e.access, c.sql)
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		slices.Sort(f.Tables)
		want := slices.Clone(c.tables)
		slices.Sort(want)
		if !slices.Equal(f.Tables, want) { // nil and empty are equal
			t.Errorf("%s: tables %v, want %v", c.sql, f.Tables, want)
		}
		if !slices.Equal(f.Functions, c.functions) {
			t.Errorf("%s: functions %v, want %v", c.sql, f.Functions, c.functions)
		}
	}

	for _, c := range []struct{ sql, contains string }{
		{"SELECT * FROM information_schema.tables", "only read tables of this workspace (found information_schema.tables)"},
		{"SELECT * FROM temp.main.t", "only read tables of this workspace"},
		{"SELECT * FROM orders WHERE region IN (SELECT 'x' FROM system.main.anything)", "only read tables of this workspace"},
		{"WITH d AS (DELETE FROM orders RETURNING *) SELECT * FROM d", "can't change data (found DELETE"},
		{"WITH d AS (INSERT INTO orders VALUES ('x', 1) RETURNING *) SELECT * FROM d", "can't change data (found INSERT"},
		{"SELECT * FROM (WITH d AS (UPDATE orders SET amount = 0 RETURNING *) SELECT * FROM d)", "can't change data (found UPDATE"},
		{"DELETE FROM orders", notAnalysis},
		{"SELECT nope FROM orders", notAnalysis},
		{"SELECT * FROM ghost", notAnalysis},
	} {
		_, err := e.deps.Of(e.ctx, e.access, c.sql)
		wantKind(t, err, apperr.KindInvalid, c.contains)
	}
	// Nothing ran: refusing a data-changing CTE changed no data.
	e.sql(t, "INSERT INTO orders VALUES ('North', 1)")
	_, err := e.analyses.Create(e.ctx, e.access, NewAnalysis{Name: "wipe", SQL: "WITH d AS (DELETE FROM orders RETURNING *) SELECT * FROM d"})
	wantKind(t, err, apperr.KindInvalid, "can't change data")
	if got := e.rows(t, "SELECT count(*) FROM orders"); got != "1" {
		t.Fatalf("orders rows: %s", got)
	}
}

func TestDeleteDropsEachKindOfObject(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE raw_t AS SELECT 1 AS x", "CREATE VIEW raw_v AS SELECT 1 AS x",
		"CREATE MACRO raw_m(a) AS TABLE SELECT a AS x",
		// A table and a macro may share a name.
		"CREATE TABLE twin AS SELECT 1 AS x", "CREATE MACRO twin(a) AS TABLE SELECT a AS x")
	e.paste(t, "src", "x INTEGER", "(1), (2)")
	e.create(t, "an_view", "SELECT * FROM src", entities.MaterializeView)
	e.create(t, "an_table", "SELECT * FROM src", entities.MaterializeTable)
	e.create(t, "an_macro", "SELECT * FROM src WHERE x = {x:INTEGER}", entities.MaterializeView)

	kinds, err := e.catalog.Kinds(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Kind{
		"raw_t": KindTable, "raw_v": KindView, "raw_m": KindView, "twin": KindTable, "src": KindSource,
		"an_view": KindAnalysis, "an_table": KindAnalysis, "an_macro": KindAnalysis,
	}
	for n, k := range want {
		if kinds[n] != k {
			t.Errorf("kind of %s: %s, want %s", n, kinds[n], k)
		}
	}
	if tbl, err := e.catalog.Describe(e.ctx, e.access, "raw_m"); err != nil || tbl.Engine != EngineMacro || len(tbl.Columns) != 1 {
		t.Fatalf("raw macro: %+v %v", tbl, err)
	}
	if tbl, err := e.catalog.Describe(e.ctx, e.access, "RAW_T"); err != nil || tbl.Name != "raw_t" || tbl.Rows.Int64 != 1 {
		t.Fatalf("describe in another case: %+v %v", tbl, err)
	}
	for _, n := range []string{"raw_t", "raw_v", "raw_m", "twin", "an_macro", "an_view", "an_table", "src"} {
		dropped, err := e.catalog.Delete(e.ctx, e.access, n, false)
		if err != nil || !slices.Equal(dropped, []string{n}) {
			t.Fatalf("delete %s: %v %v", n, dropped, err)
		}
	}
	objs, err := e.catalog.objects(e.ctx, e.access)
	if err != nil || len(objs) != 0 {
		t.Fatalf("left: %+v %v", objs, err)
	}
	if all, _ := e.analyses.List(e.ctx, e.access); len(all) != 0 {
		t.Fatalf("analyses left: %+v", all)
	}
}

func TestViewersChangeNothing(t *testing.T) {
	e := setup(t)
	e.paste(t, "src", "x INTEGER", "(1)")
	viewer := e.access
	viewer.Role = entities.RoleViewer
	_, err := e.analyses.Create(e.ctx, viewer, NewAnalysis{Name: "v", SQL: "SELECT 1"})
	wantKind(t, err, apperr.KindForbidden, "editors")
	_, err = e.catalog.Delete(e.ctx, viewer, "src", true)
	wantKind(t, err, apperr.KindForbidden, "editors")
	// Reading is fine.
	if _, err := e.catalog.Describe(e.ctx, viewer, "src"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.profiler.Profile(e.ctx, viewer, "src"); err != nil {
		t.Fatal(err)
	}
}

// A rebuild swaps the new table in one transaction: readers see the old data or the new, never the
// name missing, and views built on the table keep working (DuckDB binds them by name when read).
func TestRefreshSwapsAtomically(t *testing.T) {
	e := setup(t)
	e.paste(t, "src", "x BIGINT", "(1), (2), (3)")
	tbl := e.create(t, "total", "SELECT sum(x) AS s FROM src", entities.MaterializeTable)
	e.sql(t, "CREATE VIEW doubled AS SELECT s * 2 AS d FROM total")

	var stop atomic.Bool
	var reads atomic.Int64
	var failure atomic.Value
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for !stop.Load() {
				// Read through a session directly: query.Service's streaming isn't what's tested here.
				var n int64
				err := e.engine.Session(e.ctx, e.access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
					return ses.QueryRow(ctx, "SELECT count(d) FROM doubled", nil, &n)
				})
				if err != nil {
					failure.Store(err)
					return
				}
				if n != 1 {
					failure.Store(fmt.Errorf("%d rows", n))
					return
				}
				reads.Add(1)
			}
		})
	}
	for i := range 20 {
		if _, err := e.analyses.Refresh(e.ctx, e.access, tbl.ID); err != nil {
			t.Fatalf("refresh %d: %v", i, err)
		}
	}
	// A change of the column's type: the view still reads it.
	if _, err := e.analyses.Update(e.ctx, e.access, tbl.ID, null.StringFrom("SELECT CAST(sum(x) AS DOUBLE) AS s FROM src"), ""); err != nil {
		t.Fatal(err)
	}
	stop.Store(true)
	wg.Wait()
	if err, _ := failure.Load().(error); err != nil {
		t.Fatalf("a reader saw: %v", err)
	}
	if reads.Load() == 0 {
		t.Fatal("no reads")
	}
	if got := e.rows(t, "SELECT d FROM doubled"); got != "12.0" {
		t.Fatalf("doubled: %s", got)
	}
}

// A cancelled build rolls back: the old data stays, no temporary table is left, and the session's
// connection isn't left inside a transaction.
func TestCancelledRebuildLeavesTheOldTable(t *testing.T) {
	e := setup(t)
	e.paste(t, "src", "x BIGINT", "(1), (2)")
	tbl := e.create(t, "slow", "SELECT count(*) AS n FROM src", entities.MaterializeTable)
	ctx, cancel := context.WithTimeout(e.ctx, 300*time.Millisecond)
	defer cancel()
	_, err := e.analyses.Update(ctx, e.access, tbl.ID,
		null.StringFrom("SELECT count(*) AS n FROM range(100000000000) a, src WHERE a.range % 7 = 3"), "")
	if err == nil {
		t.Fatal("the build should have been interrupted")
	}
	if got := e.rows(t, "SELECT n FROM slow"); got != "2" {
		t.Fatalf("old data: %s", got)
	}
	if got := e.rows(t, "SELECT count(*) FROM duckdb_tables() WHERE suffix(table_name, '__refresh')"); got != "0" {
		t.Fatalf("leftover temporary tables: %s", got)
	}
	a, err := e.analyses.Get(e.ctx, e.access, tbl.ID)
	if err != nil || a.SQL != "SELECT count(*) AS n FROM src" {
		t.Fatalf("metadata changed: %+v %v", a, err)
	}
	// Trusted connections are pooled: more DDL works, and its effects are committed.
	for i := range 5 {
		if _, err := e.analyses.Refresh(e.ctx, e.access, tbl.ID); err != nil {
			t.Fatalf("refresh %d: %v", i, err)
		}
	}
	e.create(t, "after", "SELECT * FROM slow", entities.MaterializeView)
	if got := e.rows(t, "SELECT n FROM after"); got != "2" {
		t.Fatalf("after: %s", got)
	}
}

// An analysis changes kind as its SQL gains or loses placeholders, and renames work for each kind.
func TestKindChangesAndRenames(t *testing.T) {
	e := setup(t)
	e.paste(t, "src", "region VARCHAR, n BIGINT", "('a', 1), ('b', 2)")
	a := e.create(t, "pick", "SELECT * FROM src", entities.MaterializeView)
	if _, err := e.analyses.Update(e.ctx, e.access, a.ID, null.StringFrom("SELECT * FROM src WHERE region = {region:VARCHAR}"), ""); err != nil {
		t.Fatal(err)
	}
	if eng, _ := e.catalog.Engine(e.ctx, e.access, "pick"); eng != EngineMacro {
		t.Fatalf("engine %q", eng)
	}
	if got := e.rows(t, "SELECT n FROM pick('b')"); got != "2" {
		t.Fatalf("macro: %s", got)
	}
	renamed, err := e.analyses.Rename(e.ctx, e.access, a.ID, "chosen")
	if err != nil || renamed.Name != "chosen" {
		t.Fatalf("rename macro: %+v %v", renamed, err)
	}
	if got := e.rows(t, "SELECT n FROM chosen('a')"); got != "1" {
		t.Fatalf("renamed macro: %s", got)
	}
	if eng, _ := e.catalog.Engine(e.ctx, e.access, "pick"); eng != "" {
		t.Fatalf("old macro left: %q", eng)
	}
	// Back to a table, then a view, renaming each.
	if _, err := e.analyses.Update(e.ctx, e.access, a.ID, null.StringFrom("SELECT * FROM src"), entities.MaterializeTable); err != nil {
		t.Fatal(err)
	}
	if eng, _ := e.catalog.Engine(e.ctx, e.access, "chosen"); eng != EngineTable {
		t.Fatalf("engine %q", eng)
	}
	if _, err := e.analyses.Rename(e.ctx, e.access, a.ID, "kept"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.analyses.Update(e.ctx, e.access, a.ID, null.String{}, entities.MaterializeView); err != nil {
		t.Fatal(err)
	}
	if _, err := e.analyses.Rename(e.ctx, e.access, a.ID, "final"); err != nil {
		t.Fatal(err)
	}
	if eng, _ := e.catalog.Engine(e.ctx, e.access, "final"); eng != EngineView {
		t.Fatalf("engine %q", eng)
	}
	if got := e.rows(t, "SELECT count(*) FROM final"); got != "2" {
		t.Fatalf("final: %s", got)
	}
	// Names are taken whatever their case.
	_, err = e.catalog.RequireNewName(e.ctx, e.access, "FINAL")
	wantKind(t, err, apperr.KindConflict, "already exists")
	if strings.Contains(e.rows(t, "SELECT string_agg(table_name, ',') FROM duckdb_tables()"), "__refresh") {
		t.Fatal("leftover temporary table")
	}
}

// List shows each name once, with its columns; a macro sharing a table's name doesn't hide the table.
func TestCatalogList(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE orders AS SELECT 1 AS id, 'x' AS note")
	e.sql(t, "CREATE VIEW recent AS SELECT id FROM orders")
	e.sql(t, "CREATE MACRO orders(p) AS TABLE SELECT * FROM orders WHERE id > p")
	e.sql(t, "CREATE MACRO by_id(p) AS TABLE SELECT * FROM orders WHERE id = p")
	list, err := e.catalog.List(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, tb := range list {
		var cols []string
		for _, c := range tb.Columns {
			cols = append(cols, c.Name+" "+c.Type)
		}
		got = append(got, tb.Name+"/"+tb.Engine+"/"+string(tb.Kind)+"("+strings.Join(cols, ",")+")")
	}
	want := "by_id/Macro/view() orders/Table/table(id INTEGER,note VARCHAR) recent/View/view(id INTEGER)"
	if strings.Join(got, " ") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
}
