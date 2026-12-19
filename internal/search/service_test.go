package search

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

func TestPhrases(t *testing.T) {
	for query, want := range map[string][]string{
		`  revenue  region `:      {"revenue", "region"},
		`'CO2 from Energy' sheet`: {"CO2 from Energy", "sheet"},
		`"a b" 'c d' e`:           {"a b", "c d", "e"},
		`it's open`:               {"it's", "open"},
		`'unterminated quote`:     {"'unterminated", "quote"},
		`Sales sales ''`:          {"Sales"},
		``:                        nil,
	} {
		if got := Phrases(query); !slices.Equal(got, want) {
			t.Errorf("Phrases(%q) = %q, want %q", query, got, want)
		}
	}
}

func TestSnippet(t *testing.T) {
	text := "SELECT *\n  FROM read_xlsx('in.xlsx', sheet = 'CO2 from Energy')  \nWHERE 1"
	if s, line := snippet(text, []string{"co2 FROM"}); s != "FROM read_xlsx('in.xlsx', sheet = 'CO2 from Energy')" || line != 2 {
		t.Fatalf("%q %d", s, line)
	}
	if s, line := snippet(text, []string{"nowhere"}); s != "" || line != 0 {
		t.Fatalf("%q %d", s, line)
	}
	long := strings.Repeat("x", 300) + "needle" + strings.Repeat("y", 300)
	s, _ := snippet(long, []string{"NEEDLE"})
	if !strings.Contains(s, "needle") || !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") || len([]rune(s)) != snippetRunes+2 {
		t.Fatalf("cut snippet: %q", s)
	}
}

type fakeIndex struct {
	docs  []entities.SearchDoc
	asked []string
	limit int
}

func (f *fakeIndex) Search(_ context.Context, _ int64, phrases []string, limit int) ([]entities.SearchDoc, error) {
	f.asked, f.limit = phrases, limit
	return f.docs, nil
}

type fakeTables []analysis.Table

func (f fakeTables) List(context.Context, entities.WorkspaceAccess) ([]analysis.Table, error) {
	return f, nil
}

func TestSearchMergesIndexAndCatalog(t *testing.T) {
	index := &fakeIndex{docs: []entities.SearchDoc{
		{Kind: entities.SearchCell, ID: 7, Body: "SELECT region, sum(revenue)\nFROM sales GROUP BY 1", NotebookID: 3, NotebookTitle: "Q1", CellKind: entities.CellSQL},
		{Kind: entities.SearchAnalysis, ID: 9, Title: "sales_by_region", Body: "SELECT 1"},
		// A short phrase ("by") is checked here, not by the index.
		{Kind: entities.SearchCube, ID: 4, Title: "orders", Body: "sql: SELECT * FROM sales"},
	}}
	tables := fakeTables{
		{Name: "sales", Columns: []analysis.Column{{Name: "region"}, {Name: "amount", Description: "In EUR, by sales date"}}},
		{Name: "costs", Columns: []analysis.Column{{Name: "region"}}},
	}
	s := &Service{index: index, tables: tables}
	hits, err := s.Search(context.Background(), entities.WorkspaceAccess{}, "SALES by", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(index.asked, []string{"SALES"}) || index.limit != DefaultLimit*4 {
		t.Fatalf("index asked %q, limit %d", index.asked, index.limit)
	}
	var got []string
	for _, h := range hits {
		got = append(got, string(h.Kind)+":"+h.Title)
	}
	// Name matches first: the analysis, then the catalog's column (its note has both phrases; "sales"
	// isn't in a column name, so it ranks with the cell).
	want := []string{"analysis:sales_by_region", "cell:", "column:sales.amount"}
	if !slices.Equal(got, want) {
		t.Fatalf("hits %q, want %q", got, want)
	}
	if c := hits[1]; c.Line != 2 || c.Snippet != "FROM sales GROUP BY 1" || c.NotebookID != 3 {
		t.Fatalf("cell hit: %+v", c)
	}
	if c := hits[2]; c.Table != "sales" || c.Column != "amount" || c.Snippet != "In EUR, by sales date" {
		t.Fatalf("column hit: %+v", c)
	}

	if _, err := s.Search(context.Background(), entities.WorkspaceAccess{}, "ab 'c'", 0); apperr.KindOf(err) != apperr.KindInvalid {
		t.Fatalf("short query: %v", err)
	}
}
