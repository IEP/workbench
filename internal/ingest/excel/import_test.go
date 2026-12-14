package excel

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func messy(t *testing.T) string {
	t.Helper()
	var x xlsx
	x.sheet("Report").
		row(0, 0, "Sales report").merge(0, 0, 0, 5).
		row(2, 0, "Region", "Amount (€)", "Sold on", "Rep.name", "", "Code").
		// Region merged vertically over two rows: fill-down
		row(3, 0, "North", 12.5, xdate{1965, 5, 1}, "Ana", nil, "00123").merge(3, 0, 4, 0).
		row(4, 0, nil, 7, xdate{2024, 1, 4}, "Budi", nil, "00456").
		row(6, 0, "East", "unknown", xdate{2024, 2, 11}, "Chen", nil, "00789").
		row(7, 0, "Total", 19.5, nil, nil, nil, nil)
	return x.write(t, filepath.Join(t.TempDir(), "m.xlsx"))
}

func TestPreviewResolvesLayoutAndTypes(t *testing.T) {
	p := mustPreview(t, messy(t), Options{})
	if p.Resolved.Range.String != "A3:F7" || p.Resolved.HeaderRows.Int64 != 1 {
		t.Errorf("resolved %s with %d header rows", p.Resolved.Range.String, p.Resolved.HeaderRows.Int64)
	}
	if got := columnNamesOf(p.Columns); !slices.Equal(got, []string{"Region", "Amount (€)", "Sold on", "Rep.name", "Code"}) {
		t.Errorf("empty column E is left out: %v", got)
	}
	want := []ColumnType{TypeString, TypeString, TypeDate, TypeString, TypeString}
	if got := columnTypesOf(p.Columns); !slices.Equal(got, want) {
		t.Errorf("'unknown' makes Amount text; codes keep zeros: %v", got)
	}
	if len(p.Rows) != 3 {
		t.Fatalf("rows = %d", len(p.Rows))
	}
	if p.Rows[1][0].String != "North" {
		t.Errorf("merged Region is filled down: %v", p.Rows[1][0])
	}
	if p.Rows[0][2].String != "1965-05-01" {
		t.Errorf("pre-1970 date: %v", p.Rows[0][2])
	}
	if !slices.ContainsFunc(p.Notes, func(n string) bool { return strings.Contains(n, "Total") }) {
		t.Errorf("notes = %v", p.Notes)
	}
}

func TestWriteHonoursChoicesAndCountsNullifiedCells(t *testing.T) {
	f := messy(t)
	p := mustPreview(t, f, Options{})
	w, lines := mustWrite(t, f, p.Resolved, []ColumnChoice{
		{Key: "B", Name: "amount", Type: TypeFloat64, Include: true},
		{Key: "D", Include: false},
	})
	var names []string
	for _, c := range w.Columns {
		names = append(names, c.Name)
	}
	if !slices.Equal(names, []string{"Region", "amount", "Sold on", "Code"}) {
		t.Errorf("names = %v", names)
	}
	if w.Columns[1].Type != TypeFloat64 || w.Rows != 3 {
		t.Errorf("type = %v, rows = %d", w.Columns[1].Type, w.Rows)
	}
	if !slices.Equal(w.Nullified, []ColumnCount{{Column: "amount", N: 1}}) {
		t.Errorf("'unknown' became NULL: %v", w.Nullified)
	}
	want := []string{
		`["North","12.5","1965-05-01","00123"]`,
		`["North","7","2024-01-04","00456"]`,
		`["East",null,"2024-02-11","00789"]`,
	}
	if !slices.Equal(lines, want) {
		t.Errorf("lines = %v", lines)
	}
}

func TestRawModeKeepsEverythingAsText(t *testing.T) {
	f := messy(t)
	p := mustPreview(t, f, Options{Raw: nullBool(true)})
	if p.Columns[0].Name != "_row" {
		t.Errorf("first column = %s", p.Columns[0].Name)
	}
	if got := columnNamesOf(p.Columns[1:]); !slices.Equal(got, []string{"A", "B", "C", "D", "E", "F"}) {
		t.Errorf("names = %v", got)
	}
	for _, c := range p.Columns[1:] {
		if c.Inferred != TypeString {
			t.Errorf("%s is %v", c.Name, c.Inferred)
		}
	}
	w, lines := mustWrite(t, f, p.Resolved, nil)
	if w.Rows != 6 {
		t.Errorf("every non-blank row, including title and total: %d", w.Rows)
	}
	if !strings.HasPrefix(lines[0], `[1,"Sales report"`) {
		t.Errorf("first line = %s", lines[0])
	}
}

func TestManualRangeAndHeaderRowsOverride(t *testing.T) {
	p := mustPreview(t, messy(t), Options{Range: nullString("A4:C8"), HeaderRows: nullInt(0), IncludeRowNumber: nullBool(true)})
	if got := columnNamesOf(p.Columns); !slices.Equal(got, []string{"_row", "column_A", "column_B", "column_C"}) {
		t.Errorf("names = %v", got)
	}
	if p.Rows[0][0].String != "4" {
		t.Errorf("first row number = %v", p.Rows[0][0])
	}
	if len(p.Rows) != 4 {
		t.Errorf("Total row included when the user says so: %d rows", len(p.Rows))
	}
}

func TestStopAfterBlankRows(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "a", "b").row(1, 0, 1, 2).row(2, 0, 3, 4).row(6, 0, "notes below the table", nil)
	})
	p := mustPreview(t, f, Options{Range: nullString("A1:B"), HeaderRows: nullInt(1), StopAfterBlankRows: nullInt(2)})
	if p.SampledDataRows != 2 {
		t.Errorf("rows = %d", p.SampledDataRows)
	}
}

func TestMissingValueMarkersDontForceText(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "area", "unemployed", "rate", "flag").
			row(1, 0, "A", 1200, 3.5, "[c]").
			row(2, 0, "B", "[c]", "[c]", "x").
			row(3, 0, "C", 900, "..", "[c]").
			row(4, 0, "D", 1100, 2.9, "[c]")
	})
	p := mustPreview(t, f, Options{})
	if got := columnTypesOf(p.Columns); !slices.Equal(got, []ColumnType{TypeString, TypeInt64, TypeFloat64, TypeString}) {
		t.Errorf("a column of only markers stays text: %v", got)
	}
	if s := p.Columns[1].Summary; !strings.Contains(s, "1 missing-value marker ([c]) → NULL") {
		t.Errorf("summary = %s", s)
	}
	var out strings.Builder
	w, err := Write(f, 0, p.Resolved, nil, &out, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Nullified) != 0 {
		t.Errorf("markers are not reported as misfits: %v", w.Nullified)
	}
	if !slices.Equal(w.Markers, []ColumnCount{{"unemployed", 1}, {"rate", 2}}) {
		t.Errorf("markers = %v", w.Markers)
	}
	if line := strings.Split(out.String(), "\n")[1]; line != `["B",null,null,"x"]` {
		t.Errorf("line 2 = %s", line)
	}
}

func TestColumnTypeParsing(t *testing.T) {
	for in, want := range map[string]ColumnType{
		"":                 "",
		"   ":              "",
		"\u00a0":           "",
		"\x1c":             "",
		"date":             TypeDate,
		"DATE":             TypeDate,
		"float64":          TypeFloat64,
		"INT64":            TypeInt64,
		"Decimal(38, 10)":  TypeDecimal,
		"timestamp":        TypeDateTime,
		"VarChar":          TypeString,
		" Int64 ":          TypeInt64,
		"\u00a0date\u00a0": TypeDate,
		"\tdatetime\n":     TypeDateTime,
		"ınt64":            TypeInt64, // upper-cases to INT64
	} {
		if got, err := ParseColumnType(in); err != nil || got != want {
			t.Errorf("ParseColumnType(%q) = %v, %v", in, got, err)
		}
	}
	_, err := ParseColumnType("Nope")
	requireInvalid(t, err, "Unknown column type 'Nope'")
	_, err = ParseColumnType(" UInt8 ")
	requireInvalid(t, err, "Unknown column type 'UInt8'")
}

func TestConversions(t *testing.T) {
	num := func(s string) Cell {
		d, ok := parseDecimal(s)
		if !ok {
			t.Fatalf("bad number %q", s)
		}
		return numberCell(d)
	}
	tests := []struct {
		typ  ColumnType
		cell Cell
		want string // the preview text; "NULL" for NULL
	}{
		{TypeInt64, num("7.000"), "7"},
		{TypeInt64, num("7.5"), "NULL"},
		{TypeInt64, stringCell(" 12 "), "12"},
		{TypeFloat64, num("1.0"), "1.0"},
		{TypeDecimal, stringCell("1e3"), "1E+3"},
		{TypeFloat64, stringCell("NaN"), "NULL"},
		{TypeFloat64, stringCell("0x10"), "NULL"},
		{TypeBool, stringCell("Yes"), "true"},
		{TypeBool, stringCell("maybe"), "NULL"},
		{TypeDate, stringCell("2023-02-29"), "NULL"},
		{TypeDate, stringCell("2024-02-29"), "2024-02-29"},
		{TypeDateTime, stringCell("2024-01-04 13:30:00"), "2024-01-04 13:30"},
		{TypeDateTime, stringCell("2024-01-04T13:30:05.120"), "2024-01-04 13:30:05.120"},
		{TypeDateTime, stringCell("2024-01-04"), "2024-01-04 00:00:00"},
		{TypeString, stringCell(" "), " "}, // a no-break space is content
		{TypeString, errorCell("#N/A"), "NULL"},
	}
	for _, tc := range tests {
		got := tc.typ.convert(tc.cell).text()
		text := "NULL"
		if got.Valid {
			text = got.String
		}
		if text != tc.want {
			t.Errorf("%v.convert(%q) = %q, want %q", tc.typ, tc.cell.Text, text, tc.want)
		}
	}
}

func TestDecimalText(t *testing.T) {
	tests := []struct{ in, str, plain string }{
		{"1.0", "1.0", "1"},
		{"0.00", "0.00", "0"},
		{"1E10", "1E+10", "10000000000"},
		{"-0.0000001", "-1E-7", "-0.0000001"},
		{"0.012345678901234501", "0.012345678901234501", "0.012345678901234501"},
		{"1.2345678901234501E-2", "0.012345678901234501", "0.012345678901234501"},
		{"45294.5", "45294.5", "45294.5"},
	}
	for _, tc := range tests {
		d, ok := parseDecimal(tc.in)
		if !ok || d.String() != tc.str || d.stripped().plain() != tc.plain {
			t.Errorf("%s: String %s, plain %s", tc.in, d.String(), d.stripped().plain())
		}
	}
	for _, bad := range []string{"", ".", "1e", "inf", "1/2", " 1", "1e99999999"} {
		if _, ok := parseDecimal(bad); ok {
			t.Errorf("%q should not parse", bad)
		}
	}
}

func TestJSONStrings(t *testing.T) {
	got := string(appendJSONString(nil, "a\"b\\c\n\x01<é>"))
	if want := `"a\"b\\c\n\u0001<é>"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
