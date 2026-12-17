package notebook

import (
	"context"
	"fmt"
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
	"github.com/IEP/workbench/internal/workspace"
)

type chainEnv struct {
	ctx     context.Context
	svc     *Service
	chains  *Chains
	queries *query.Service
	editor  entities.WorkspaceAccess
	viewer  entities.WorkspaceAccess
	nb      int64
	engine  *duck.Engine
	cfg     *config.Config
	db      *store.DB
	catalog *analysis.Catalog
}

func newChainEnv(t *testing.T) chainEnv {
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
	users := store.NewUserRepo(db)
	uid, err := users.Create(ctx, entities.User{Username: "ann", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wsID, err := store.NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	ws := entities.Workspace{ID: wsID}
	e := chainEnv{
		ctx:     ctx,
		svc:     NewService(db.Tx(), store.NewNotebookRepo(db), store.NewCellRepo(db), store.NewRevisionRepo(db), store.NewFolderRepo(db), users),
		queries: query.NewService(engine, cfg),
		editor:  entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleEditor, Via: entities.ViaCLI},
		viewer:  entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleViewer},
		engine:  engine, cfg: cfg, db: db,
		catalog: analysis.NewCatalog(engine, store.NewDataSourceRepo(db), store.NewAnalysisRepo(db), store.NewCubeRepo(db),
			store.NewTableNoteRepo(db), store.NewReferenceRepo(db)),
	}
	e.chains = NewChains(engine, e.svc)
	nb, err := e.svc.Create(ctx, e.editor, "Chain", null.Int{})
	if err != nil {
		t.Fatal(err)
	}
	e.nb = nb.ID
	if _, err := e.queries.RunSmall(ctx, e.editor, `CREATE TABLE orders AS
		SELECT * FROM (VALUES (1, 'north', 10), (2, 'south', 20), (3, 'north', 30), (4, 'east', 5)) t(id, region, amount)`, nil); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e chainEnv) add(t *testing.T, name, sql string) entities.Cell {
	t.Helper()
	c, err := e.svc.AddCell(e.ctx, e.editor, e.nb, NewCell{Kind: entities.CellSQL, Name: null.NewString(name, name != ""), Content: sql})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// run compiles the cell's saved SQL, checks it is one statement, and runs it as a viewer.
func (e chainEnv) run(t *testing.T, c entities.Cell, params map[string]string) []string {
	t.Helper()
	sql, err := e.chains.Compile(e.ctx, e.viewer, c.ID, c.Content)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	res, err := e.queries.RunSmall(e.ctx, e.viewer, sql, params)
	if err != nil {
		t.Fatalf("run %s: %v", sql, err)
	}
	rows := make([]string, len(res.Rows))
	for i, r := range res.Rows {
		rows[i] = string(r)
	}
	return rows
}

func TestChainOfThreeCellsWithAParameterUpstream(t *testing.T) {
	e := newChainEnv(t)
	e.add(t, "", "SELECT 1") // unnamed: never read
	paid := e.add(t, "paid", "SELECT * FROM orders WHERE amount >= {min:INTEGER} -- big enough;\n;")
	byRegion := e.add(t, "by_region", "SELECT region, sum(amount)::INT AS total FROM paid GROUP BY region")
	top := e.add(t, "Top", "WITH ranked AS (SELECT * FROM By_Region ORDER BY total DESC)\nSELECT region, total FROM ranked LIMIT 1")

	sql, err := e.chains.Compile(e.ctx, e.viewer, top.ID, top.Content)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sql, "WITH\n\"paid\" AS (") || !strings.Contains(sql, "\"by_region\" AS (") || strings.Count(sql, "WITH") != 1 {
		t.Errorf("compiled:\n%s", sql)
	}
	if got := e.run(t, top, map[string]string{"min": "10"}); strings.Join(got, ",") != `["north",40]` {
		t.Errorf("top: %v", got)
	}
	if got := e.run(t, top, map[string]string{"min": "15"}); strings.Join(got, ",") != `["north",30]` {
		t.Errorf("top, min 15: %v", got)
	}
	if got := e.run(t, byRegion, map[string]string{"min": "25"}); strings.Join(got, ",") != `["north",30]` {
		t.Errorf("by_region: %v", got)
	}
	// The cell runs as sent, not as saved.
	if sql, err := e.chains.Compile(e.ctx, e.viewer, byRegion.ID, "SELECT count(*) FROM paid"); err != nil || !strings.HasSuffix(sql, "\nSELECT count(*) FROM paid") {
		t.Errorf("draft: %q %v", sql, err)
	}

	deps, err := e.chains.Dependencies(e.ctx, e.viewer, e.nb)
	if err != nil || len(deps) != 4 {
		t.Fatalf("%+v %v", deps, err)
	}
	if len(deps[1].Reads) != 0 || deps[2].Reads[0] != (CellRead{CellID: paid.ID, Name: "paid"}) || deps[3].Reads[0].CellID != byRegion.ID {
		t.Errorf("deps: %+v", deps)
	}
}

func TestChainLeavesUnrelatedSQLAlone(t *testing.T) {
	e := newChainEnv(t)
	e.add(t, "paid", "SELECT * FROM orders")
	for _, sql := range []string{
		"SELECT * FROM orders  -- no cell here\n",
		"CREATE TABLE x AS SELECT 1",
		"SELECT 1; SELECT 2",
		"SELEC broken",
	} {
		c := e.add(t, "", sql)
		if got, err := e.chains.Compile(e.ctx, e.viewer, c.ID, sql); err != nil || got != sql {
			t.Errorf("%q: %q %v", sql, got, err)
		}
	}
	cube, err := e.svc.AddCell(e.ctx, e.editor, e.nb, NewCell{Kind: entities.CellCube})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.chains.Compile(e.ctx, e.viewer, cube.ID, "SELECT * FROM paid"); err != nil || got != "SELECT * FROM paid" {
		t.Errorf("cube cell: %q %v", got, err)
	}
}

func TestChainForwardReferenceAndCycle(t *testing.T) {
	e := newChainEnv(t)
	a := e.add(t, "a", "SELECT * FROM b")
	b := e.add(t, "b", "SELECT * FROM a")
	c := e.add(t, "c", "SELECT * FROM later")
	e.add(t, "later", "SELECT 1")

	_, err := e.chains.Compile(e.ctx, e.viewer, a.ID, a.Content)
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "read each other") || !strings.Contains(err.Error(), "(b)") {
		t.Errorf("cycle: %v", err)
	}
	// b reads a, which reads b below it: the cycle is a's error, named.
	if _, err := e.chains.Compile(e.ctx, e.viewer, b.ID, b.Content); apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "(a)") {
		t.Errorf("cycle from b: %v", err)
	}
	_, err = e.chains.Compile(e.ctx, e.viewer, c.ID, c.Content)
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "'later'") || !strings.Contains(err.Error(), "below") {
		t.Errorf("forward: %v", err)
	}
	deps, err := e.chains.Dependencies(e.ctx, e.viewer, e.nb)
	if err != nil || deps[0].Error == "" || deps[2].Error == "" || deps[3].Error != "" {
		t.Errorf("deps: %+v %v", deps, err)
	}
}

func TestChainCellNameShadowsTable(t *testing.T) {
	e := newChainEnv(t)
	// A cell below named like a table doesn't change what an earlier cell reads.
	first := e.add(t, "", "SELECT count(*)::INT FROM orders")
	// In the cell itself, its own name is the table.
	e.add(t, "orders", "SELECT * FROM orders WHERE region = 'north'")
	below := e.add(t, "", "SELECT count(*)::INT FROM orders")
	if got := e.run(t, first, nil); got[0] != "[4]" {
		t.Errorf("above: %v", got)
	}
	if got := e.run(t, below, nil); got[0] != "[2]" {
		t.Errorf("below reads the cell: %v", got)
	}
	// A qualified name is always the table.
	q := e.add(t, "", "SELECT count(*)::INT FROM main.orders")
	if got := e.run(t, q, nil); got[0] != "[4]" {
		t.Errorf("qualified: %v", got)
	}
	// Two cells above with the name: ambiguous.
	e.add(t, "orders", "SELECT 1")
	amb := e.add(t, "", "SELECT * FROM orders")
	if _, err := e.chains.Compile(e.ctx, e.viewer, amb.ID, amb.Content); apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "rename") {
		t.Errorf("ambiguous: %v", err)
	}
}

func TestChainSplicesIntoTheCellsWith(t *testing.T) {
	e := newChainEnv(t)
	e.add(t, "", "")
	// Named like the table it reads twice: in a WITH RECURSIVE clause it would read itself.
	e.add(t, "orders", "SELECT * FROM orders WHERE region = 'north' UNION ALL SELECT * FROM orders WHERE region = 'east'")
	own := e.add(t, "", "/* the cell's own WITH */ with n AS (SELECT 2 AS i)\nSELECT count(*)::INT FROM n, orders")
	sql, err := e.chains.Compile(e.ctx, e.viewer, own.ID, own.Content)
	if err != nil || !strings.HasPrefix(sql, "/* the cell's own WITH */ with\n\"orders\" AS (") {
		t.Fatalf("%q %v", sql, err)
	}
	if got := e.run(t, own, nil); got[0] != "[3]" {
		t.Errorf("spliced: %v", got)
	}
	c := e.add(t, "", "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2)\nSELECT count(*)::INT AS c FROM n, orders")
	if got := e.run(t, c, nil); got[0] != "[6]" {
		t.Errorf("recursive: %v", got)
	}
	// An empty cell above can't be read.
	e.add(t, "", "")
	empty, err := e.svc.AddCell(e.ctx, e.editor, e.nb, NewCell{Kind: entities.CellSQL, Key: null.StringFrom("blank")})
	if err != nil {
		t.Fatal(err)
	}
	r := e.add(t, "", "SELECT * FROM blank")
	if _, err := e.chains.Compile(e.ctx, e.viewer, r.ID, r.Content); apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty upstream (cell %d): %v", empty.ID, err)
	}
}

// A cell checked as typed: the cells it reads are compiled in, so their names aren't errors, and a
// problem is placed in the draft's own text.
func TestCheckChainedCellDraft(t *testing.T) {
	e := newChainEnv(t)
	e.add(t, "paid", "SELECT * FROM orders WHERE amount >= {min:INTEGER}")
	mine := e.add(t, "mine", "")
	check := func(draft string) []query.Problem {
		t.Helper()
		sql, err := e.chains.Compile(e.ctx, e.viewer, mine.ID, draft)
		if err != nil {
			t.Fatal(err)
		}
		ps, err := e.queries.Check(e.ctx, e.viewer, sql, draft)
		if err != nil {
			t.Fatal(err)
		}
		return ps
	}
	if ps := check("WITH x AS (SELECT 1 AS one)\nSELECT region, one FROM paid, x"); len(ps) != 0 {
		t.Fatalf("valid: %+v", ps)
	}
	ps := check("WITH x AS (SELECT 1 AS one)\nSELECT regoin FROM paid, x")
	if len(ps) != 1 || ps[0].Line.Int64 != 2 || ps[0].Column.Int64 != 8 || ps[0].Length != 6 {
		t.Fatalf("unknown column: %+v", ps)
	}
}

func TestAnalysisFromAChainedCellIsRefused(t *testing.T) {
	e := newChainEnv(t)
	an := analysis.NewService(e.engine, e.cfg, analysis.NewDependencies(e.engine), e.catalog, e.db.Tx(),
		store.NewAnalysisRepo(e.db), store.NewDataSourceRepo(e.db), store.NewCellRepo(e.db), workspace.NewTableLocks())
	an.UseCells(e.chains)
	north := e.add(t, "north", "SELECT * FROM orders WHERE region = 'north'")
	reader := e.add(t, "", "SELECT count(*) FROM north")
	// orders is a table too, but below a cell named orders it reads the cell: as an analysis it would
	// silently read the table instead.
	e.add(t, "orders", "SELECT * FROM orders WHERE amount > 10")
	shadowed := e.add(t, "", "SELECT count(*) FROM orders")
	for what, c := range map[string]entities.Cell{"reader": reader, "shadowed": shadowed} {
		_, err := an.Create(e.ctx, e.editor, analysis.NewAnalysis{Name: "a_" + what, CellID: null.IntFrom(c.ID)})
		if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "WITH") {
			t.Errorf("%s: want refused, got %v", what, err)
		}
	}
	_, err := an.Create(e.ctx, e.editor, analysis.NewAnalysis{Name: "a_reader", CellID: null.IntFrom(reader.ID)})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("cell %d (north)", north.ID)) {
		t.Errorf("doesn't name the cell read: %v", err)
	}
	// The SQL sent counts, not the saved text: inlined, it's fine.
	saved, err := an.Create(e.ctx, e.editor, analysis.NewAnalysis{
		Name: "a_ok", CellID: null.IntFrom(reader.ID),
		SQL: "WITH north AS (SELECT * FROM orders WHERE region = 'north') SELECT count(*) FROM north",
	})
	if err != nil {
		t.Fatal(err)
	}
	// An update from the cell is checked the same way; without a cell, it's plain SQL over tables.
	if _, err := an.UpdateFromCell(e.ctx, e.editor, saved.Analysis.ID, reader.ID, reader.Content, ""); apperr.KindOf(err) != apperr.KindInvalid {
		t.Errorf("update from the cell: %v", err)
	}
	if _, err := an.Update(e.ctx, e.editor, saved.Analysis.ID, null.StringFrom("SELECT count(*) FROM orders"), ""); err != nil {
		t.Errorf("plain update: %v", err)
	}
	// An unknown name, with no cell to tell, fails loudly as a missing table.
	if _, err := an.Create(e.ctx, e.editor, analysis.NewAnalysis{Name: "a_cli", SQL: reader.Content}); err == nil || !strings.Contains(err.Error(), "north") {
		t.Errorf("without a cell: %v", err)
	}
}
