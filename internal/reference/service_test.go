package reference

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
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/store"
)

type env struct {
	ctx     context.Context
	access  entities.WorkspaceAccess
	viewer  entities.WorkspaceAccess
	queries *query.Service
	catalog *analysis.Catalog
	sources *store.DataSourceRepo
	svc     *Service
}

func setup(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60},
		Query:   config.Query{MaxResultRows: 1000, MaxExecutionTimeSeconds: 30, MaxExportRows: 100, MaxExportBytes: 1 << 20, WarnRows: 50},
	}
	engine := duck.New(cfg, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users, workspaces := store.NewUserRepo(db), store.NewWorkspaceRepo(db)
	uid, err := users.Create(ctx, entities.User{Username: "ann", DisplayName: "Ann", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	vid, err := users.Create(ctx, entities.User{Username: "vic", DisplayName: "Vic", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	ws := entities.Workspace{Slug: "test", Name: "Test", CreatedAt: entities.Now()}
	if ws.ID, err = workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	sources := store.NewDataSourceRepo(db)
	refs := store.NewReferenceRepo(db)
	catalog := analysis.NewCatalog(engine, sources, store.NewAnalysisRepo(db), store.NewCubeRepo(db), store.NewTableNoteRepo(db), refs)
	return env{
		ctx:     ctx,
		access:  entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleEditor},
		viewer:  entities.WorkspaceAccess{Workspace: ws, UserID: vid, Role: entities.RoleViewer},
		queries: query.NewService(engine, cfg),
		catalog: catalog,
		sources: sources,
		svc:     NewService(engine, catalog, refs, users, db.Tx()),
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

// rows is a query's result as lines of tab-separated values (NULL for nulls).
func (e env) rows(t *testing.T, sql string) string {
	t.Helper()
	res, err := e.queries.RunSmall(e.ctx, e.access, sql, nil)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	cells, err := res.Strings()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, row := range cells {
		var vals []string
		for _, c := range row {
			if c.Valid {
				vals = append(vals, c.Text)
			} else {
				vals = append(vals, "NULL")
			}
		}
		lines = append(lines, strings.Join(vals, "\t"))
	}
	return strings.Join(lines, "\n")
}

func (e env) mark(t *testing.T, table string) Grid {
	t.Helper()
	if _, err := e.svc.Mark(e.ctx, e.access, table); err != nil {
		t.Fatal(err)
	}
	g, err := e.svc.Rows(e.ctx, e.access, table)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func s(v string) null.String { return null.StringFrom(v) }

func TestEditCellsAndHistory(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE targets (region VARCHAR, target DOUBLE)", "INSERT INTO targets VALUES ('north', 10), ('south', 20)")
	g := e.mark(t, "targets")
	if len(g.Rows) != 2 || len(g.Columns) != 2 || g.Rows[0].Key == 0 {
		t.Fatalf("grid = %+v", g)
	}
	north := g.Rows[0].Key
	res, err := e.svc.Apply(e.ctx, e.access, "targets", []Op{
		{Kind: OpSet, Key: north, Column: "target", Old: s("10.0"), New: s("12.5")},
		{Kind: OpInsert, Values: map[string]null.String{"region": s("east"), "target": s("7")}},
	})
	if err != nil || len(res.Errors) > 0 {
		t.Fatalf("apply: %v %+v", err, res.Errors)
	}
	if got := e.rows(t, "SELECT region, target FROM targets ORDER BY region"); got != "east\t7.0\nnorth\t12.5\nsouth\t20.0" {
		t.Fatalf("rows = %q", got)
	}
	if _, err := e.svc.Apply(e.ctx, e.access, "targets", []Op{{Kind: OpDelete, Key: res.Inserted[0]}}); err != nil {
		t.Fatal(err)
	}
	hist, err := e.svc.History(e.ctx, e.viewer, "targets", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 3 || hist[0].Kind != entities.EditDelete || hist[0].Row["region"] != s("east") ||
		hist[2].Kind != entities.EditSet || hist[2].Old != s("10.0") || hist[2].New != s("12.5") || hist[2].EditedBy.Int64 != e.access.UserID {
		t.Fatalf("history = %+v", hist)
	}
	// Reverting the delete puts the row back under its key; reverting the set restores the old value.
	if res, err := e.svc.Revert(e.ctx, e.access, "targets", hist[0].ID); err != nil || len(res.Errors) > 0 || res.Inserted[0] != hist[0].RowKey.Int64 {
		t.Fatalf("revert delete: %v %+v", err, res)
	}
	if res, err := e.svc.Revert(e.ctx, e.access, "targets", hist[2].ID); err != nil || len(res.Errors) > 0 {
		t.Fatalf("revert set: %v %+v", err, res)
	}
	if got := e.rows(t, "SELECT region, target FROM targets ORDER BY region"); got != "east\t7.0\nnorth\t10.0\nsouth\t20.0" {
		t.Fatalf("after reverts = %q", got)
	}
	hist, _ = e.svc.History(e.ctx, e.access, "targets", 0)
	if len(hist) != 5 || !hist[0].Reverts.Valid {
		t.Fatalf("history after reverts = %+v", hist)
	}
}

func TestConflictAndTypeErrorsApplyNothing(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE m (code VARCHAR, n BIGINT)", "INSERT INTO m VALUES ('a', 1)")
	g := e.mark(t, "m")
	key := g.Rows[0].Key
	if _, err := e.svc.Apply(e.ctx, e.access, "m", []Op{{Kind: OpSet, Key: key, Column: "n", Old: s("1"), New: s("2")}}); err != nil {
		t.Fatal(err)
	}
	// A second editor still holding "1" conflicts; the valid op with it is not applied either.
	res, err := e.svc.Apply(e.ctx, e.access, "m", []Op{
		{Kind: OpSet, Key: key, Column: "code", Old: s("a"), New: s("b")},
		{Kind: OpSet, Key: key, Column: "n", Old: s("1"), New: s("3")},
		{Kind: OpInsert, Values: map[string]null.String{"n": s("lots")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 2 || !res.Errors[0].Conflict || res.Errors[0].Op != 1 || res.Errors[1].Conflict ||
		res.Errors[1].Column != "n" || !strings.Contains(res.Errors[1].Message, "BIGINT") {
		t.Fatalf("errors = %+v", res.Errors)
	}
	if got := e.rows(t, "SELECT code, n FROM m"); got != "a\t2" {
		t.Fatalf("rows = %q", got)
	}
	// Empty is NULL in a number column.
	if res, err := e.svc.Apply(e.ctx, e.access, "m", []Op{{Kind: OpSet, Key: key, Column: "n", Old: s("2"), New: s("")}}); err != nil || len(res.Errors) > 0 {
		t.Fatalf("clear: %v %+v", err, res)
	}
	if got := e.rows(t, "SELECT code, n FROM m"); got != "a\tNULL" {
		t.Fatalf("rows = %q", got)
	}
}

func TestViewersOnlyRead(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE m (code VARCHAR)", "INSERT INTO m VALUES ('a')")
	g := e.mark(t, "m")
	if _, err := e.svc.Rows(e.ctx, e.viewer, "m"); err != nil {
		t.Fatal(err)
	}
	forbidden := func(err error) {
		t.Helper()
		if apperr.KindOf(err) != apperr.KindForbidden {
			t.Fatalf("err = %v, want forbidden", err)
		}
	}
	_, err := e.svc.Apply(e.ctx, e.viewer, "m", []Op{{Kind: OpDelete, Key: g.Rows[0].Key}})
	forbidden(err)
	_, err = e.svc.Mark(e.ctx, e.viewer, "m")
	forbidden(err)
	_, err = e.svc.Unmark(e.ctx, e.viewer, "m")
	forbidden(err)
	_, err = e.svc.AddColumn(e.ctx, e.viewer, "m", "x", "")
	forbidden(err)
	_, err = e.svc.Create(e.ctx, e.viewer, "n", []Column{{Name: "x"}})
	forbidden(err)
}

func TestRawSQLRowsGetKeys(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE m (code VARCHAR)", "INSERT INTO m VALUES ('a')")
	e.mark(t, "m")
	// Rows added (or copied, keys and all) with SQL get keys of their own before the next edit.
	e.sql(t, "INSERT INTO m (code) VALUES ('b')", "INSERT INTO m SELECT * FROM m")
	g, err := e.svc.Rows(e.ctx, e.access, "m")
	if err != nil {
		t.Fatal(err)
	}
	keys := map[int64]bool{}
	for _, r := range g.Rows {
		if r.Key == 0 || keys[r.Key] {
			t.Fatalf("rows = %+v", g.Rows)
		}
		keys[r.Key] = true
	}
	if len(keys) != 4 {
		t.Fatalf("rows = %+v", g.Rows)
	}
	last := g.Rows[3]
	if res, err := e.svc.Apply(e.ctx, e.access, "m", []Op{{Kind: OpSet, Key: last.Key, Column: "code", Old: last.Values[0], New: s("z")}}); err != nil || len(res.Errors) > 0 {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if got := e.rows(t, "SELECT count(*) FROM m WHERE code = 'z'"); got != "1" {
		t.Fatalf("z rows = %s", got)
	}
}

func TestCreateAddColumnAndUnmark(t *testing.T) {
	e := setup(t)
	if _, err := e.svc.Create(e.ctx, e.access, "aliases", []Column{{Name: "alias"}, {Name: "code", Type: "varchar"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(e.ctx, e.access, "bad", []Column{{Name: "x", Type: "STRUCT(a INT)"}}); apperr.KindOf(err) != apperr.KindInvalid {
		t.Fatalf("struct type: %v", err)
	}
	if _, err := e.svc.Apply(e.ctx, e.access, "aliases", []Op{{Kind: OpInsert, Values: map[string]null.String{"alias": s("UK"), "code": s("GBR")}}}); err != nil {
		t.Fatal(err)
	}
	tb, err := e.svc.AddColumn(e.ctx, e.access, "aliases", "weight", "double")
	if err != nil || !tb.Editable {
		t.Fatalf("add column: %v %+v", err, tb)
	}
	if got := e.rows(t, "SELECT alias, code, weight FROM aliases"); got != "UK\tGBR\tNULL" {
		t.Fatalf("rows = %q", got)
	}
	tb, err = e.svc.Unmark(e.ctx, e.access, "aliases")
	if err != nil || tb.Editable || len(tb.Columns) != 3 {
		t.Fatalf("unmark: %v %+v", err, tb)
	}
	if _, err := e.svc.Rows(e.ctx, e.access, "aliases"); apperr.KindOf(err) != apperr.KindInvalid {
		t.Fatalf("rows of a plain table: %v", err)
	}
}

func TestMarkRefusals(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE big AS SELECT range AS n FROM range(10001)", "CREATE VIEW v AS SELECT 1 AS x",
		"CREATE TABLE nested (l INTEGER[])", "CREATE TABLE snap (x INTEGER)")
	for _, name := range []string{"big", "v", "nested"} {
		if _, err := e.svc.Mark(e.ctx, e.access, name); apperr.KindOf(err) != apperr.KindInvalid {
			t.Fatalf("mark %s: %v", name, err)
		}
	}
	if _, err := e.sources.Create(e.ctx, entities.DataSource{
		WorkspaceID: e.access.WorkspaceID(), TableName: "snap", Kind: "url", Definition: null.StringFrom("{}"), CreatedAt: entities.Now(),
		Schedule: entities.RefreshSchedule{EveryMinutes: null.IntFrom(60)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mark(e.ctx, e.access, "snap"); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("mark a scheduled import: %v", err)
	}
	// Dropped and created again under the name, a table doesn't inherit the old one's editing.
	e.sql(t, "CREATE TABLE m (x INTEGER)")
	e.mark(t, "m")
	if _, err := e.catalog.Delete(e.ctx, e.access, "m", false); err != nil {
		t.Fatal(err)
	}
	e.sql(t, "CREATE TABLE m (x INTEGER)")
	if tb, err := e.catalog.Describe(e.ctx, e.access, "m"); err != nil || tb.Editable {
		t.Fatalf("recreated: %v %+v", err, tb)
	}
}
