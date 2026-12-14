package excel

import (
	"slices"
	"strings"
	"testing"
)

// Multiple areas, excluded rows/cells, skipped prefixes, repeated headers and section labels.

type ruleOpts struct {
	rng, excludeRows, excludeCells string
	headerRows                     *int
	skipPrefixes                   []string
	repeated, sections             *bool
}

func (r ruleOpts) options() Options {
	o := Options{SkipRowsStartingWith: r.skipPrefixes}
	if r.rng != "" {
		o.Range = nullString(r.rng)
	}
	if r.headerRows != nil {
		o.HeaderRows = nullInt(*r.headerRows)
	}
	if r.excludeRows != "" {
		o.ExcludeRows = nullString(r.excludeRows)
	}
	if r.excludeCells != "" {
		o.ExcludeCells = nullString(r.excludeCells)
	}
	if r.repeated != nil {
		o.SkipRepeatedHeaders = nullBool(*r.repeated)
	}
	if r.sections != nil {
		o.SectionRows = nullBool(*r.sections)
	}
	return o
}

func ptr[T any](v T) *T { return &v }

func writeResolved(t *testing.T, f string, p PreviewResult) []string {
	t.Helper()
	_, lines := mustWrite(t, f, p.Resolved, nil)
	return lines
}

func TestStackedTablesWithTheSameHeaderAreOfferedCombined(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "North office")
		s.row(1, 0, "month", "sales", "units")
		for i := 0; i < 3; i++ {
			s.row(2+i, 0, "m"+itoa(i), float64(i)*10, i)
		}
		s.row(7, 0, "South office")
		s.row(8, 0, "month", "sales", "units")
		for i := 0; i < 4; i++ {
			s.row(9+i, 0, "m"+itoa(i), float64(i)*20, i)
		}
	})
	p := mustPreview(t, f, Options{})
	if p.Resolved.Range.String != "A2:C5, A9:C13" {
		t.Errorf("range = %s", p.Resolved.Range.String)
	}
	if p.SampledDataRows != 7 {
		t.Errorf("the second header row is dropped as a repeat: %d rows", p.SampledDataRows)
	}
	if got := columnNamesOf(p.Columns); !slices.Equal(got, []string{"month", "sales", "units"}) {
		t.Errorf("names = %v", got)
	}
	if p.Columns[1].Inferred != TypeInt64 {
		t.Errorf("whole numbers, and no header text leaked in: %v", p.Columns[1].Inferred)
	}
	if n := len(writeResolved(t, f, p)); n != 7 {
		t.Errorf("wrote %d lines", n)
	}
}

func TestExplicitAreasMustHaveTheSameWidth(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) { s.row(0, 0, "a", "b").row(1, 0, 1, 2) })
	_, err := previewFile(f, ruleOpts{rng: "A1:B2, D1:F2", headerRows: ptr(1)}.options())
	requireInvalid(t, err, "same number of columns")
}

func TestSideBySideAreasKeepAreaOrderWhenWritten(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "k", "v").row(0, 3, "k", "v")
		for i := 1; i <= 3; i++ {
			s.row(i, 0, "left"+itoa(i), i).row(i, 3, "right"+itoa(i), i*10)
		}
	})
	p := mustPreview(t, f, ruleOpts{rng: "A1:B4, D1:E4", headerRows: ptr(1)}.options())
	want := []string{`["left1",1]`, `["left2",2]`, `["left3",3]`, `["right1",10]`, `["right2",20]`, `["right3",30]`}
	if got := writeResolved(t, f, p); !slices.Equal(got, want) {
		t.Errorf("lines = %v", got)
	}
}

func TestExcludedRowsCellsAndPrefixes(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "item", "qty", "price")
		s.row(1, 0, "a", 1, 1.5)
		s.row(2, 0, "b", 2, 2.5)
		s.row(3, 0, "Subtotal", 3, 4.0)     // skipped by prefix
		s.row(4, 0, "c", 3, "see note")     // C5 blanked by excludeCells
		s.row(5, 0, "junk", "junk", "junk") // excluded by row number
		s.row(6, 0, "d", 4, 4.5)
		s.row(7, 0, "SUBTOTAL", 7, 9.0) // case-insensitive
	})
	hint := mustPreview(t, f, ruleOpts{rng: "A1:C8", headerRows: ptr(1)}.options())
	if !slices.ContainsFunc(hint.Notes, func(n string) bool { return strings.HasPrefix(n, "2 rows start with 'Subtotal'") }) {
		t.Errorf("notes = %v", hint.Notes)
	}
	p := mustPreview(t, f, ruleOpts{
		rng: "A1:C8", headerRows: ptr(1), excludeRows: "6", excludeCells: "C5",
		skipPrefixes: []string{"subtotal", "jumlah"},
	}.options())
	if p.SampledDataRows != 4 {
		t.Errorf("rows = %d", p.SampledDataRows)
	}
	if p.Columns[2].Inferred != TypeFloat64 {
		t.Errorf("the note cell no longer forces text: %v", p.Columns[2].Inferred)
	}
	for _, n := range []string{"2 rows skipped by their first word", "1 row excluded"} {
		if !slices.Contains(p.Notes, n) {
			t.Errorf("notes %v lack %q", p.Notes, n)
		}
	}
	want := []string{`["a",1,"1.5"]`, `["b",2,"2.5"]`, `["c",3,null]`, `["d",4,"4.5"]`}
	if got := writeResolved(t, f, p); !slices.Equal(got, want) {
		t.Errorf("lines = %v", got)
	}
}

func TestRepeatedHeaderAfterAPageBreakIsDropped(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "id", "amount")
		s.row(1, 0, 1, 10).row(2, 0, 2, 20)
		s.row(3, 0, "ID", "Amount") // page-break repeat (case differs)
		s.row(4, 0, 3, 30)
	})
	p := mustPreview(t, f, Options{})
	if p.SampledDataRows != 3 || p.Columns[0].Inferred != TypeInt64 {
		t.Errorf("rows = %d, type = %v", p.SampledDataRows, p.Columns[0].Inferred)
	}
	if !slices.Contains(p.Notes, "1 repeated header row skipped") {
		t.Errorf("notes = %v", p.Notes)
	}
	kept := mustPreview(t, f, ruleOpts{repeated: ptr(false)}.options())
	if kept.SampledDataRows != 4 {
		t.Errorf("can be turned off: %d rows", kept.SampledDataRows)
	}
}

func TestSectionLabelsBecomeAColumn(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "product", "qty", "price")
		s.row(1, 0, "Region: North")
		s.row(2, 0, "apple", 3, 1.0).row(3, 0, "pear", 1, 2.0)
		s.row(4, 0, "Region: South")
		s.row(5, 0, "apple", 5, 1.1)
	})
	p := mustPreview(t, f, Options{})
	if !p.Resolved.SectionRows.Valid || !p.Resolved.SectionRows.Bool {
		t.Error("auto: two label rows found")
	}
	if got := columnNamesOf(p.Columns); !slices.Equal(got, []string{"section", "product", "qty", "price"}) {
		t.Errorf("names = %v", got)
	}
	if got := p.Rows[1][0]; got.String != "Region: North" {
		t.Errorf("section of row 2 = %v", got)
	}
	want := []string{`["Region: North","apple",3,"1.0"]`, `["Region: North","pear",1,"2.0"]`, `["Region: South","apple",5,"1.1"]`}
	if got := writeResolved(t, f, p); !slices.Equal(got, want) {
		t.Errorf("lines = %v", got)
	}
	off := mustPreview(t, f, ruleOpts{sections: ptr(false)}.options())
	if off.SampledDataRows != 5 {
		t.Errorf("turned off: label rows stay as data: %d", off.SampledDataRows)
	}
}

func TestMergedMultiRowHeaderNamesMatchBetweenPreviewAndWrite(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 1, "2023", nil).merge(0, 1, 0, 2)
		s.row(1, 0, "region", "Q1", "Q2")
		s.row(2, 0, "north", 1, 2).row(3, 0, "south", 3, 4)
	})
	p := mustPreview(t, f, Options{})
	want := []string{"region", "2023 Q1", "2023 Q2"}
	if got := columnNamesOf(p.Columns); !slices.Equal(got, want) {
		t.Errorf("preview names = %v", got)
	}
	w, _ := mustWrite(t, f, p.Resolved, nil)
	var got []string
	for _, c := range w.Columns {
		got = append(got, c.Name)
	}
	if !slices.Equal(got, want) {
		t.Errorf("written names = %v", got)
	}
}

func TestRowListParsing(t *testing.T) {
	rows, err := parseRowSet("10-12, 25 300-")
	if err != nil {
		t.Fatal(err)
	}
	for row, want := range map[int]bool{11: true, 25: true, 100_000: true, 13: false} {
		if rows.contains(row) != want {
			t.Errorf("contains(%d) = %v", row, !want)
		}
	}
	if _, err := parseRowSet("12-10"); err == nil {
		t.Error("12-10 should be refused")
	}
	if r, err := parseRanges("B4:F20; B30:F55"); err != nil || len(r) != 2 {
		t.Errorf("ranges = %v, %v", r, err)
	}
}

func TestRangeParsing(t *testing.T) {
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"B4:E200", "B4:E200", true},
		{" $B$4 : $E ", "B4:E", true},
		{"C7", "C7:C7", true},
		{"E4:B9", "", false},
		{"B9:E4", "", false},
		{"B0", "", false},
		{"4B", "", false},
		{"B99999999999", "", false},
	}
	for _, tc := range tests {
		r, err := parseRange(tc.in)
		if (err == nil) != tc.ok || (tc.ok && r.String() != tc.want) {
			t.Errorf("parseRange(%q) = %v, %v", tc.in, r, err)
		}
	}
}
