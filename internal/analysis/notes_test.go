package analysis

import (
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

func TestNotesFollowTheirTable(t *testing.T) {
	e := setup(t)
	e.paste(t, "ei_series", "country VARCHAR, entity_type VARCHAR, value DOUBLE", "('Indonesia', 'country', 1.5)")

	if _, err := e.catalog.SetNote(e.ctx, e.access, "EI_SERIES", "", "  Never sum across entity_type.  "); err != nil {
		t.Fatal(err)
	}
	tb, err := e.catalog.SetNote(e.ctx, e.access, "ei_series", "VALUE", "In Mt CO2.")
	if err != nil {
		t.Fatal(err)
	}
	if tb.Description != "Never sum across entity_type." || tb.Columns[2].Description != "In Mt CO2." || tb.Columns[0].Description != "" {
		t.Fatalf("describe %+v", tb)
	}
	list, err := e.catalog.List(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Description != "Never sum across entity_type." || list[0].Columns[2].Description != "In Mt CO2." {
		t.Fatalf("list %+v", list)
	}

	if _, err := e.catalog.SetNote(e.ctx, e.access, "ei_series", "nope", "x"); apperr.KindOf(err) != apperr.KindNotFound {
		t.Errorf("unknown column: %v", err)
	}
	if _, err := e.catalog.SetNote(e.ctx, e.access, "missing", "", "x"); apperr.KindOf(err) != apperr.KindNotFound {
		t.Errorf("unknown table: %v", err)
	}
	if _, err := e.catalog.SetNote(e.ctx, e.access, "ei_series", "", strings.Repeat("x", maxNoteChars+1)); apperr.KindOf(err) != apperr.KindInvalid {
		t.Errorf("too long: %v", err)
	}
	viewer := e.access
	viewer.Role = entities.RoleViewer
	if _, err := e.catalog.SetNote(e.ctx, viewer, "ei_series", "", "x"); apperr.KindOf(err) != apperr.KindForbidden {
		t.Errorf("viewer: %v", err)
	}

	// Blank clears.
	if tb, err = e.catalog.SetNote(e.ctx, e.access, "ei_series", "value", " "); err != nil || tb.Columns[2].Description != "" {
		t.Fatalf("clear: %+v %v", tb, err)
	}

	// A dropped table's notes don't come back with a new table of the same name.
	if _, err := e.catalog.Delete(e.ctx, e.access, "ei_series", false); err != nil {
		t.Fatal(err)
	}
	e.paste(t, "ei_series", "country VARCHAR", "('Viet Nam')")
	if tb, err = e.catalog.Describe(e.ctx, e.access, "ei_series"); err != nil || tb.Description != "" {
		t.Fatalf("after drop: %+v %v", tb, err)
	}
}

func TestNotesMoveWithARenamedAnalysis(t *testing.T) {
	e := setup(t)
	e.paste(t, "orders", "id INTEGER, amount DOUBLE", "(1, 2.5)")
	saved, err := e.analyses.Create(e.ctx, e.access, NewAnalysis{Name: "big_orders", SQL: "SELECT * FROM orders WHERE amount > 1"})
	if err != nil {
		t.Fatal(err)
	}
	a := saved.Analysis
	if _, err := e.catalog.SetNote(e.ctx, e.access, "big_orders", "amount", "In euros."); err != nil {
		t.Fatal(err)
	}
	if _, err := e.analyses.Rename(e.ctx, e.access, a.ID, "large_orders"); err != nil {
		t.Fatal(err)
	}
	tb, err := e.catalog.Describe(e.ctx, e.access, "large_orders")
	if err != nil || tb.Columns[1].Description != "In euros." {
		t.Fatalf("%+v %v", tb, err)
	}
}

func TestStaleNotesDontAttachToANewName(t *testing.T) {
	e := setup(t)
	e.paste(t, "orders", "id INTEGER, amount DOUBLE", "(1, 2.5)")
	e.sql(t, "CREATE TABLE scratch AS SELECT 1 AS amount")
	if _, err := e.catalog.SetNote(e.ctx, e.access, "scratch", "amount", "Old caveat."); err != nil {
		t.Fatal(err)
	}
	// Dropped with raw SQL: the catalog never hears of it.
	e.sql(t, "DROP TABLE scratch")
	saved, err := e.analyses.Create(e.ctx, e.access, NewAnalysis{Name: "big", SQL: "SELECT * FROM orders"})
	if err != nil {
		t.Fatal(err)
	}
	a := saved.Analysis
	if _, err := e.catalog.SetNote(e.ctx, e.access, "big", "amount", "In euros."); err != nil {
		t.Fatal(err)
	}
	if _, err := e.analyses.Rename(e.ctx, e.access, a.ID, "scratch"); err != nil {
		t.Fatal(err)
	}
	tb, err := e.catalog.Describe(e.ctx, e.access, "scratch")
	if err != nil || tb.Columns[1].Description != "In euros." {
		t.Fatalf("%+v %v", tb, err)
	}
}
