package store

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/domain/entities"
)

// The index follows inserts, edits and deletes (cascades included) through its triggers, matches
// substrings case-insensitively, and never crosses workspaces.
func TestSearchIndexFollowsWrites(t *testing.T) {
	ctx := context.Background()
	db := open(t)
	now := entities.Now()
	workspaces := NewWorkspaceRepo(db)
	ws, err := workspaces.Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	other, err := workspaces.Create(ctx, entities.Workspace{Slug: "o", Name: "O", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	notebooks, cells, analyses := NewNotebookRepo(db), NewCellRepo(db), NewAnalysisRepo(db)
	index := NewSearchIndex(db)
	nid, err := notebooks.Create(ctx, entities.Notebook{WorkspaceID: ws, Title: "Emissions review", CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	sqlText := "SELECT *\nFROM read_xlsx('in.xlsx', sheet = 'CO2 from Energy')"
	cid, err := cells.Create(ctx, entities.Cell{NotebookID: nid, Position: 0, Kind: entities.CellSQL, Content: sqlText, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := analyses.Create(ctx, entities.Analysis{
		WorkspaceID: other, Name: "co2_other", SQL: "SELECT 'co2 from energy'", Materialization: entities.MaterializeView,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	search := func(phrases ...string) []entities.SearchDoc {
		t.Helper()
		docs, err := index.Search(ctx, ws, phrases, 50)
		if err != nil {
			t.Fatal(err)
		}
		return docs
	}

	docs := search("co2 from energy")
	if len(docs) != 1 || docs[0].Kind != entities.SearchCell || docs[0].ID != cid || docs[0].NotebookID != nid ||
		docs[0].NotebookTitle != "Emissions review" || docs[0].Body != sqlText {
		t.Fatalf("substring in cell: %+v", docs)
	}
	if docs := search("emission", "xlsx"); len(docs) != 0 {
		t.Fatalf("phrases must all match one document: %+v", docs)
	}
	if docs := search(`"quoted" OR x`); len(docs) != 0 {
		t.Fatalf("operators are literal: %+v", docs)
	}

	c, err := cells.Get(ctx, nid, cid)
	if err != nil {
		t.Fatal(err)
	}
	c.Content = "SELECT 1"
	if err := cells.Update(ctx, c); err != nil {
		t.Fatal(err)
	}
	if docs := search("energy"); len(docs) != 0 {
		t.Fatalf("edited cell still indexed: %+v", docs)
	}
	if docs := search("review"); len(docs) != 1 || docs[0].Kind != entities.SearchNotebook || docs[0].ID != nid {
		t.Fatalf("notebook title: %+v", docs)
	}

	macros := NewMacroNoteRepo(db)
	if err := macros.Put(ctx, entities.MacroNote{WorkspaceID: ws, Macro: "yoy", Description: "Year over year growth", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if docs := search("over year"); len(docs) != 1 || docs[0].Kind != entities.SearchMacro || docs[0].Title != "yoy" {
		t.Fatalf("macro note: %+v", docs)
	}
	// Putting it again is an upsert: the update trigger replaces the document.
	if err := macros.Put(ctx, entities.MacroNote{WorkspaceID: ws, Macro: "yoy", Description: "Growth on the previous period", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if docs := search("over year"); len(docs) != 0 {
		t.Fatalf("replaced macro note still indexed: %+v", docs)
	}
	if docs := search("previous period"); len(docs) != 1 || docs[0].Title != "yoy" {
		t.Fatalf("replaced macro note: %+v", docs)
	}

	aid, err := analyses.Create(ctx, entities.Analysis{
		WorkspaceID: ws, Name: "emissions_by_year", SQL: "SELECT year, sum(co2) FROM ei_series GROUP BY year",
		Materialization: entities.MaterializeView, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if docs := search("sum(co2)"); len(docs) != 1 || docs[0].Kind != entities.SearchAnalysis || docs[0].ID != aid {
		t.Fatalf("analysis: %+v", docs)
	}
	a, err := analyses.Get(ctx, ws, aid)
	if err != nil {
		t.Fatal(err)
	}
	a.SQL = "SELECT 2"
	if err := analyses.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	if docs := search("sum(co2)"); len(docs) != 0 {
		t.Fatalf("edited analysis still indexed: %+v", docs)
	}

	cubes := NewCubeRepo(db)
	cubeID, err := cubes.Create(ctx, entities.Cube{WorkspaceID: ws, Name: "orders", YAML: "name: orders\nsql_table: orders_raw\n", CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if docs := search("orders_raw"); len(docs) != 1 || docs[0].Kind != entities.SearchCube || docs[0].ID != cubeID {
		t.Fatalf("cube: %+v", docs)
	}
	cb, err := cubes.Get(ctx, ws, cubeID)
	if err != nil {
		t.Fatal(err)
	}
	cb.YAML = "name: orders\nsql_table: orders_clean\n"
	if err := cubes.Update(ctx, cb); err != nil {
		t.Fatal(err)
	}
	if docs := search("orders_raw"); len(docs) != 0 {
		t.Fatalf("edited cube still indexed: %+v", docs)
	}
	if err := cubes.Delete(ctx, cubeID); err != nil {
		t.Fatal(err)
	}
	if docs := search("orders_clean"); len(docs) != 0 {
		t.Fatalf("deleted cube still indexed: %+v", docs)
	}

	if err := notebooks.Delete(ctx, ws, nid); err != nil {
		t.Fatal(err)
	}
	if docs := search("select 1"); len(docs) != 0 {
		t.Fatalf("cells of a deleted notebook still indexed: %+v", docs)
	}
	if docs, err := index.Search(ctx, other, []string{"co2"}, 50); err != nil || len(docs) != 1 || docs[0].Title != "co2_other" {
		t.Fatalf("other workspace: %+v %v", docs, err)
	}
	if err := workspaces.Delete(ctx, other); err != nil {
		t.Fatal(err)
	}
	if docs, err := index.Search(ctx, other, []string{"co2"}, 50); err != nil || len(docs) != 0 {
		t.Fatalf("deleted workspace still indexed: %+v %v", docs, err)
	}
}

// Upgrading indexes what the database already holds.
func TestSearchMigrationIndexesExistingRows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `CREATE TABLE schema_migration (version TEXT PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		version := strings.TrimSuffix(filepath.Base(name), ".sql")
		if version >= "0008" {
			continue
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := old.ExecContext(ctx, string(body)); err != nil {
			t.Fatalf("%s: %v", version, err)
		}
		if _, err := old.ExecContext(ctx, `INSERT INTO schema_migration VALUES (?, '2026-01-01 00:00:00.000')`, version); err != nil {
			t.Fatal(err)
		}
	}
	const at = "'2026-01-01 00:00:00.000'"
	for _, stmt := range []string{
		`INSERT INTO workspace (id, slug, name, created_at) VALUES (1, 'a', 'A', ` + at + `)`,
		`INSERT INTO notebook (id, workspace_id, title, created_at, updated_at) VALUES (1, 1, 'Fuel mix', ` + at + `, ` + at + `)`,
		`INSERT INTO cell (id, notebook_id, position, kind, content, created_at, updated_at) VALUES (4, 1, 0, 'markdown', 'Coal share falls', ` + at + `, ` + at + `)`,
		`INSERT INTO analysis (id, workspace_id, name, sql, materialization, created_at, updated_at) VALUES (2, 1, 'coal_share', 'SELECT 1', 'view', ` + at + `, ` + at + `)`,
		`INSERT INTO cube (id, workspace_id, name, yaml, created_at, updated_at) VALUES (3, 1, 'fuel', 'measures: coal', ` + at + `, ` + at + `)`,
		`INSERT INTO macro_note (workspace_id, macro_name, description, updated_at) VALUES (1, 'share', 'Coal over total', ` + at + `)`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%.60s: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	docs, err := NewSearchIndex(db).Search(ctx, 1, []string{"coal"}, 50)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range docs {
		got = append(got, fmt.Sprintf("%s:%d", d.Kind, d.ID))
	}
	slices.Sort(got)
	if want := []string{"analysis:2", "cell:4", "cube:3", "macro:0"}; !slices.Equal(got, want) {
		t.Fatalf("indexed %q, want %q", got, want)
	}
	if docs, err := NewSearchIndex(db).Search(ctx, 1, []string{"fuel mix"}, 50); err != nil || len(docs) != 1 || docs[0].Kind != entities.SearchNotebook {
		t.Fatalf("notebook: %+v %v", docs, err)
	}
}
