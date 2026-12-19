package search

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/store"
)

// Against a real metadata store and DuckDB catalog: a phrase quoted in a cell's SQL, a column by name,
// a table by its note; another workspace's notebooks never show up.
func TestSearchWorkspace(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60},
	}
	engine := duck.New(cfg, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := entities.Now()
	workspaces := store.NewWorkspaceRepo(db)
	ws := entities.Workspace{Slug: "w", Name: "W", CreatedAt: now}
	if ws.ID, err = workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	other, err := workspaces.Create(ctx, entities.Workspace{Slug: "o", Name: "O", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	access := entities.WorkspaceAccess{Workspace: ws, Role: entities.RoleViewer}

	err = engine.Session(ctx, ws.ID, duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		_, err := ses.Exec(ctx, `CREATE TABLE ei_series (country VARCHAR, co2_energy DOUBLE)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	notes := store.NewTableNoteRepo(db)
	if err := notes.Put(ctx, entities.TableNote{WorkspaceID: ws.ID, Table: "ei_series", Description: "From the Energy Institute review", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	notebooks, cells := store.NewNotebookRepo(db), store.NewCellRepo(db)
	for _, w := range []int64{ws.ID, other} {
		nid, err := notebooks.Create(ctx, entities.Notebook{WorkspaceID: w, Title: "Emissions", CreatedAt: now, UpdatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cells.Create(ctx, entities.Cell{
			NotebookID: nid, Kind: entities.CellSQL, Content: "SELECT * FROM ei_series -- sheet 'CO2 from Energy'", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}

	catalog := analysis.NewCatalog(engine, store.NewDataSourceRepo(db), store.NewAnalysisRepo(db), store.NewCubeRepo(db), notes, store.NewReferenceRepo(db))
	s := NewService(store.NewSearchIndex(db), catalog)
	search := func(q string) []entities.SearchHit {
		t.Helper()
		hits, err := s.Search(ctx, access, q, 0)
		if err != nil {
			t.Fatal(err)
		}
		return hits
	}

	if hits := search(`'co2 from energy'`); len(hits) != 1 || hits[0].Kind != entities.SearchCell || hits[0].NotebookTitle != "Emissions" {
		t.Fatalf("phrase: %+v", hits)
	}
	if hits := search("CO2_EN"); len(hits) != 1 || hits[0].Kind != entities.SearchColumn || hits[0].Table != "ei_series" || hits[0].Column != "co2_energy" {
		t.Fatalf("column: %+v", hits)
	}
	if hits := search("energy institute"); len(hits) != 1 || hits[0].Kind != entities.SearchTable || hits[0].Snippet != "From the Energy Institute review" {
		t.Fatalf("table note: %+v", hits)
	}
	// The table's name ranks above the cell reading it.
	if hits := search("ei_series"); len(hits) != 2 || hits[0].Kind != entities.SearchTable || hits[1].Kind != entities.SearchCell {
		t.Fatalf("name first: %+v", hits)
	}
}
