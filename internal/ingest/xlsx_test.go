package ingest

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/ingest/tabular"
)

// workbook builds a minimal .xlsx: each sheet is rows of cells (string, float64 or nil), from A1.
func workbook(t *testing.T, names []string, sheets [][][]any) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name, body string) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + body))
	}
	var overrides, entries, rels strings.Builder
	for i, name := range names {
		n := i + 1
		fmt.Fprintf(&overrides, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&entries, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, name, n, n)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, n, n)
		var data strings.Builder
		for r, row := range sheets[i] {
			fmt.Fprintf(&data, `<row r="%d">`, r+1)
			for c, v := range row {
				ref := fmt.Sprintf("%c%d", 'A'+c, r+1)
				switch v := v.(type) {
				case string:
					fmt.Fprintf(&data, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, v)
				case float64:
					fmt.Fprintf(&data, `<c r="%s"><v>%v</v></c>`, ref, v)
				}
			}
			data.WriteString(`</row>`)
		}
		add(fmt.Sprintf("xl/worksheets/sheet%d.xml", n), `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`+
			data.String()+`</sheetData></worksheet>`)
	}
	add("[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`+
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`+
		`<Default Extension="xml" ContentType="application/xml"/>`+
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`+
		overrides.String()+`</Types>`)
	add("_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	add("xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" `+
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`+entries.String()+`</sheets></workbook>`)
	add("xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+rels.String()+`</Relationships>`)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestWorkbookPreviewAdjustAndCommit(t *testing.T) {
	e := setup(t)
	wb := workbook(t, []string{"Notes", "Data"}, [][][]any{
		{{"read me"}},
		{
			{"Sales report"},
			{},
			{"Region", "Amount", "Code"},
			{"North", 12.5, "007"},
			{"South", "unknown", "042"},
			{"East", 9.0, "100"},
			{"Total", 21.5},
		},
	})
	p, err := e.upload(t, "Regional Sales.xlsx", wb)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != "xlsx" || len(p.Sheets) != 2 || p.Sheets[0].Name != "Notes" || p.Sheets[1].Name != "Data" {
		t.Fatalf("%+v", p)
	}
	p, err = e.imports.Preview(e.ctx, e.access, p.DraftID, null.ValueFrom(Options{Sheet: null.IntFrom(1)}))
	if err != nil || p.Error.Valid {
		t.Fatalf("%+v %v", p, err)
	}
	var names []string
	for _, c := range p.Columns {
		names = append(names, c.Name)
	}
	if p.Options.Sheet.Int64 != 1 || !p.Options.Sheet.Valid {
		t.Fatalf("resolved sheet: %+v", p.Options)
	}
	if strings.Join(names, ",") != "Region,Amount,Code" || p.Options.Range.String == "" || p.SuggestedTable != "regional_sales_data" {
		t.Fatalf("%q %+v", names, p)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{
		Table:   "regional_sales",
		Columns: []tabular.Choice{{Key: "B", Type: null.StringFrom("DOUBLE")}, {Key: "C", Name: null.StringFrom("code")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 3 || r.Source.Format.String != "xlsx" || len(r.Warnings) == 0 || !strings.Contains(r.Warnings[0], "Amount") {
		t.Fatalf("%+v", r)
	}
	if got := e.rows(t, "SELECT Region, Amount, code FROM regional_sales ORDER BY Region"); got != "East\t9\t100\nNorth\t12.5\t007\nSouth\t\\N\t042" {
		t.Fatalf("got %q", got)
	}
}

// Decimals reach the table with every digit (no detour through a double), dates as dates.
func TestWorkbookDecimalsAndDates(t *testing.T) {
	e := setup(t)
	wb := workbook(t, []string{"Data"}, [][][]any{{
		{"id", "amount", "day"},
		{1.0, "12345678901234567.123456789", "2024-02-29"},
		{2.0, "0.5", "2024-03-01"},
	}})
	p, err := e.upload(t, "money.xlsx", wb)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Columns: []tabular.Choice{
		{Key: "B", Type: null.StringFrom("DECIMAL(38,10)")}, {Key: "C", Type: null.StringFrom("date")},
	}})
	if err != nil || r.Rows != 2 {
		t.Fatal(r, err)
	}
	got := e.rows(t, "SELECT id, amount::VARCHAR, day::VARCHAR, typeof(amount), typeof(day) FROM money ORDER BY id")
	want := "1\t12345678901234567.1234567890\t2024-02-29\tDECIMAL(38,10)\tDATE\n2\t0.5000000000\t2024-03-01\tDECIMAL(38,10)\tDATE"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// A schema names spreadsheet columns by header or letter; a value that doesn't fit a declared type
// fails the import, detection none makes the rest text.
func TestWorkbookSchema(t *testing.T) {
	e := setup(t)
	wb := workbook(t, []string{"Data"}, [][][]any{{
		{"id", "amount", "code"},
		{1.0, 12.5, 7.0},
		{2.0, "unknown", 42.0},
	}})
	p, err := e.upload(t, "schema.xlsx", wb)
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Schema: null.StringFrom("C string, amount number"), TypeDetection: null.StringFrom("none")}
	if p, err = e.imports.Preview(e.ctx, e.access, p.DraftID, null.ValueFrom(opts)); err != nil || p.Error.Valid {
		t.Fatalf("%+v %v", p, err)
	}
	var types []string
	for _, c := range p.Columns {
		types = append(types, c.Name+" "+c.Type+"/"+c.Detected)
	}
	if got := strings.Join(types, ", "); got != "id VARCHAR/BIGINT, amount DOUBLE/VARCHAR, code VARCHAR/BIGINT" || p.Options.Schema != opts.Schema {
		t.Fatalf("got %s %+v", got, p.Options)
	}
	_, err = e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "strict"})
	if err == nil || err.Error() != "Column 'amount': 1 value didn't fit DOUBLE, the type the schema declares" {
		t.Fatalf("got %v", err)
	}
	// Chosen per column, the same type is lenient.
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "lenient", Columns: []tabular.Choice{{Key: "B", Type: null.StringFrom("DECIMAL(38,10)")}}})
	if err != nil || len(r.Warnings) == 0 {
		t.Fatal(r, err)
	}
	if got := e.rows(t, "SELECT typeof(id), typeof(code), count(amount) FROM lenient GROUP BY ALL"); got != "VARCHAR\tVARCHAR\t1" {
		t.Fatalf("got %q", got)
	}
}

// Missing-value markers in a declared column fail the import like any misfit; undeclared, they're NULL.
func TestWorkbookSchemaMarkers(t *testing.T) {
	e := setup(t)
	wb := workbook(t, []string{"Data"}, [][][]any{{
		{"region", "amount"},
		{"North", 12.5},
		{"South", "n/a"},
		{"East", ".."},
	}})
	p, err := e.upload(t, "markers.xlsx", wb)
	if err != nil {
		t.Fatal(err)
	}
	if p.Columns[1].Type != "DOUBLE" {
		t.Fatalf("markers decide no type: %+v", p.Columns)
	}
	_, err = e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "strict_markers", Options: null.ValueFrom(Options{Schema: null.StringFrom("amount float")})})
	if err == nil || err.Error() != "Column 'amount': 2 missing-value markers (like n/a, .., [c]) where the schema declares DOUBLE" {
		t.Fatalf("got %v", err)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "loose_markers"})
	if err != nil || r.Rows != 3 || e.rows(t, "SELECT count(amount) FROM loose_markers") != "1" {
		t.Fatal(r, err)
	}
}
