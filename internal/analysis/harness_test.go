package analysis

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

// env is a workspace on a real embedded DuckDB engine with a fresh metadata store, both in temporary
// directories.
type env struct {
	ctx      context.Context
	db       *store.DB
	engine   *duck.Engine
	access   entities.WorkspaceAccess
	queries  *query.Service
	catalog  *Catalog
	deps     *Dependencies
	analyses *Service
	profiler *Profiler
	sources  *store.DataSourceRepo
	cells    *store.CellRepo
	books    *store.NotebookRepo
}

func testConfig(t *testing.T) *config.Config {
	return &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60},
		Query:   config.Query{MaxResultRows: 1000, MaxExecutionTimeSeconds: 30, MaxExportRows: 100, MaxExportBytes: 1 << 20, WarnRows: 50},
	}
}

func setup(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	cfg := testConfig(t)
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
	ws := entities.Workspace{Slug: "test", Name: "Test", CreatedAt: entities.Now()}
	if ws.ID, err = workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := workspaces.PutMembership(ctx, entities.Membership{WorkspaceID: ws.ID, UserID: uid, Role: entities.RoleOwner}); err != nil {
		t.Fatal(err)
	}

	e := env{
		ctx: ctx, db: db, engine: engine, access: entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner},
		queries: query.NewService(engine, cfg), sources: store.NewDataSourceRepo(db), cells: store.NewCellRepo(db),
		books: store.NewNotebookRepo(db),
	}
	analyses := store.NewAnalysisRepo(db)
	e.catalog = NewCatalog(engine, e.sources, analyses, store.NewCubeRepo(db), store.NewTableNoteRepo(db), store.NewReferenceRepo(db))
	e.deps = NewDependencies(engine)
	e.analyses = NewService(engine, cfg, e.deps, e.catalog, db.Tx(), analyses, e.sources, e.cells, workspace.NewTableLocks())
	e.profiler = NewProfiler(e.catalog, e.queries)
	return e
}

// sql runs statements as the workspace editor.
func (e env) sql(t *testing.T, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := e.queries.RunSmall(e.ctx, e.access, s, nil); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// paste stands in for a pasted CSV import: a table and its import record.
func (e env) paste(t *testing.T, table, columns, values string) {
	t.Helper()
	e.sql(t, "CREATE TABLE "+duck.Ident(table)+" ("+columns+")", "INSERT INTO "+duck.Ident(table)+" VALUES "+values)
	if _, err := e.sources.Create(e.ctx, entities.DataSource{
		WorkspaceID: e.access.WorkspaceID(), TableName: table, Kind: "paste",
		Origin: null.StringFrom("pasted"), Format: null.StringFrom("csv"), CreatedAt: entities.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

// rows is a query result as TSV lines (NULL for nulls).
func (e env) rows(t *testing.T, sql string) string {
	t.Helper()
	return e.rowsWith(t, sql, nil)
}

func (e env) rowsWith(t *testing.T, sql string, params map[string]string) string {
	t.Helper()
	res, err := e.queries.RunSmall(e.ctx, e.access, sql, params)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return tsv(t, res)
}

func tsv(t *testing.T, res query.Result) string {
	t.Helper()
	cells, err := res.Strings()
	if err != nil {
		t.Fatal(err)
	}
	lines := make([]string, len(cells))
	for i, row := range cells {
		vals := make([]string, len(row))
		for j, c := range row {
			vals[j] = "NULL"
			if c.Valid {
				vals[j] = c.Text
			}
		}
		lines[i] = strings.Join(vals, "\t")
	}
	return strings.Join(lines, "\n")
}

func (e env) create(t *testing.T, name, sql string, mat entities.Materialization) entities.Analysis {
	t.Helper()
	a, err := e.analyses.Create(e.ctx, e.access, NewAnalysis{Name: name, SQL: sql, Materialization: mat})
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	return a.Analysis
}
