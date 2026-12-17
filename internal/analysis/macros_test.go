package analysis

import (
	"slices"
	"testing"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store"
)

// The library lists scalar macros (overloads grouped, table macros left to the catalog), the analyses
// that call them in any case or qualification, and their notes, which a table of the same name doesn't
// share.
func TestMacroLibrary(t *testing.T) {
	e := setup(t)
	lib := NewMacroLibrary(e.engine, store.NewAnalysisRepo(e.db), e.cells, store.NewMacroNoteRepo(e.db))
	e.paste(t, "sales", "year INTEGER, amount DOUBLE", "(2023, 10), (2024, 12)")
	e.sql(t,
		"CREATE MACRO yoy(a, b) AS a / b - 1, (a) AS a",
		"CREATE MACRO cagr(a, b, n) AS (a / b) ** (1 / n) - 1",
		"CREATE MACRO by_year(y) AS TABLE SELECT * FROM sales WHERE year = y",
	)
	e.create(t, "growth", "SELECT year, YOY(amount, lag(amount) OVER (ORDER BY year)) AS g FROM sales", entities.MaterializeView)
	e.create(t, "growth_main", "SELECT main.yoy(amount) AS g FROM sales WHERE amount > {min:DOUBLE}", entities.MaterializeView)
	e.create(t, "plain", "SELECT lower('x') AS l", entities.MaterializeView)
	now := entities.Now()
	nb, err := e.books.Create(e.ctx, entities.Notebook{WorkspaceID: e.access.WorkspaceID(), Title: "Growth", CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	for i, sql := range []string{"SELECT cagr(2, 1, 3)", "SELECT cagr(4, 1, 2) -- again", "SELECT broken FROM ("} {
		if _, err := e.cells.Create(e.ctx, entities.Cell{
			NotebookID: nb, Position: i, Kind: entities.CellSQL, Content: sql, Config: map[string]any{}, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := lib.List(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "cagr" || got[1].Name != "yoy" {
		t.Fatalf("macros: %+v", got)
	}
	yoy := got[1]
	if len(yoy.Signatures) != 2 || !slices.Equal(yoy.Signatures[0].Params, []string{"a"}) ||
		!slices.Equal(yoy.Signatures[1].Params, []string{"a", "b"}) || yoy.Signatures[1].Definition == "" {
		t.Errorf("signatures: %+v", yoy.Signatures)
	}
	if !slices.Equal(yoy.UsedBy, []string{"growth", "growth_main"}) || len(got[0].UsedBy) != 0 {
		t.Errorf("used by: %q %q", yoy.UsedBy, got[0].UsedBy)
	}
	// Notebook cells count once per notebook; a cell that doesn't parse calls nothing.
	if !slices.Equal(got[0].Notebooks, []string{"Growth"}) || len(yoy.Notebooks) != 0 {
		t.Errorf("notebooks: %q %q", got[0].Notebooks, yoy.Notebooks)
	}

	viewer := e.access
	viewer.Role = entities.RoleViewer
	_, err = lib.SetNote(e.ctx, viewer, "yoy", "x")
	wantKind(t, err, apperr.KindForbidden, "editors")
	_, err = lib.SetNote(e.ctx, e.access, "nope", "x")
	wantKind(t, err, apperr.KindNotFound, "nope")
	m, err := lib.SetNote(e.ctx, e.access, "YOY", " Growth over the previous value. ")
	if err != nil || m.Name != "yoy" || m.Description != "Growth over the previous value." {
		t.Fatalf("note: %+v %v", m, err)
	}
	// A table taking the macro's name and being dropped doesn't take the note along.
	e.sql(t, "CREATE TABLE yoy AS SELECT 1 AS x")
	if _, err := e.catalog.Delete(e.ctx, e.access, "yoy", false); err != nil {
		t.Fatal(err)
	}
	if m, err := lib.Get(e.ctx, e.access, "yoy"); err != nil || m.Description == "" {
		t.Fatalf("after dropping a table of the same name: %+v %v", m, err)
	}
	if m, err := lib.SetNote(e.ctx, e.access, "yoy", "  "); err != nil || m.Description != "" {
		t.Fatalf("cleared: %+v %v", m, err)
	}
}

// Get reads one macro, with its note and callers; a name nothing has is not found.
func TestGetMacro(t *testing.T) {
	e := setup(t)
	lib := NewMacroLibrary(e.engine, store.NewAnalysisRepo(e.db), e.cells, store.NewMacroNoteRepo(e.db))
	e.sql(t, "CREATE MACRO yoy(v, prev) AS v / prev - 1", "CREATE MACRO other(x) AS x")
	e.create(t, "g", "SELECT yoy(2, 1) AS g, other(1) AS o", entities.MaterializeView)
	m, err := lib.Get(e.ctx, e.access, " YOY ")
	if err != nil || m.Name != "yoy" || len(m.Signatures) != 1 || !slices.Equal(m.UsedBy, []string{"g"}) {
		t.Fatalf("%+v %v", m, err)
	}
	_, err = lib.Get(e.ctx, e.access, "nope")
	wantKind(t, err, apperr.KindNotFound, "nope")
	// A name is matched as a value, never spliced into the SQL.
	_, err = lib.Get(e.ctx, e.access, "x') OR true --")
	wantKind(t, err, apperr.KindNotFound, "No macro")
}

// A dropped macro's note goes at the next prune; a replaced macro keeps its note, and so does a macro
// that came back before the prune ran.
func TestPruneMacroNotes(t *testing.T) {
	e := setup(t)
	notes := store.NewMacroNoteRepo(e.db)
	lib := NewMacroLibrary(e.engine, store.NewAnalysisRepo(e.db), e.cells, notes)
	ws := e.access.WorkspaceID()
	e.sql(t, "CREATE MACRO a(x) AS x", "CREATE MACRO b(x) AS x", "CREATE MACRO c(x) AS x")
	for _, n := range []string{"a", "b", "c"} {
		if _, err := lib.SetNote(e.ctx, e.access, n, "note on "+n); err != nil {
			t.Fatal(err)
		}
	}
	e.sql(t, "DROP MACRO a", "CREATE OR REPLACE MACRO b(x, y) AS x + y", "DROP MACRO c", "CREATE MACRO c(x) AS x * 2")
	if err := lib.PruneNotes(e.ctx, ws); err != nil {
		t.Fatal(err)
	}
	left, err := notes.List(e.ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range left {
		names = append(names, n.Macro)
	}
	if !slices.Equal(names, []string{"b", "c"}) {
		t.Fatalf("notes left: %q", names)
	}
	// Nothing to check when there are no notes: the database isn't even read.
	if err := lib.PruneNotes(e.ctx, ws+1000); err != nil {
		t.Fatal(err)
	}
}

func TestFunctionCalls(t *testing.T) {
	tree := `{"error":false,"statements":[{"node":{"select_list":[
		{"class":"FUNCTION","function_name":"YoY","schema":"","catalog":""},
		{"class":"FUNCTION","function_name":"yoy","schema":"main","catalog":"data"},
		{"class":"FUNCTION","function_name":"f","schema":"other","catalog":""},
		{"class":"FUNCTION","function_name":"g","schema":"main","catalog":"elsewhere"}]}}]}`
	got, err := functionCalls(tree, "data")
	if err != nil || !slices.Equal(got, []string{"yoy"}) {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := functionCalls(`{"error":true,"error_message":"x"}`, "data"); err != nil || got != nil {
		t.Fatalf("parse error: %q %v", got, err)
	}
}
