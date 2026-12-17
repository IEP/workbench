package store

import (
	"context"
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

	if err := NewMacroNoteRepo(db).Put(ctx, entities.MacroNote{WorkspaceID: ws, Macro: "yoy", Description: "Year over year growth", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if docs := search("over year"); len(docs) != 1 || docs[0].Kind != entities.SearchMacro || docs[0].Title != "yoy" {
		t.Fatalf("macro note: %+v", docs)
	}

	if err := notebooks.Delete(ctx, ws, nid); err != nil {
		t.Fatal(err)
	}
	if docs := search("select"); len(docs) != 0 {
		t.Fatalf("cells of a deleted notebook still indexed: %+v", docs)
	}
	if err := workspaces.Delete(ctx, other); err != nil {
		t.Fatal(err)
	}
	if docs, err := index.Search(ctx, other, []string{"co2"}, 50); err != nil || len(docs) != 0 {
		t.Fatalf("deleted workspace still indexed: %+v %v", docs, err)
	}
}
