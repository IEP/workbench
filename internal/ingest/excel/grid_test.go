package excel

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/apperr"
)

func TestMergesAreKnownEvenWhenOnlyASampleIsRead(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.merge(0, 0, 0, 3).row(0, 0, "Title")
		for r := 1; r < 50; r++ {
			s.row(r, 0, "x"+strconv.Itoa(r), r)
		}
	})
	g := mustGrid(t, f, 5)
	if !g.Truncated {
		t.Error("expected a truncated grid")
	}
	if len(g.Merges) != 1 {
		t.Errorf("merges are stored after the rows in the sheet XML: got %d", len(g.Merges))
	}
	if g.LastRow != 50 {
		t.Errorf("last row = %d, want 50", g.LastRow)
	}
}

func TestTypesDatesBlankRowsAndHiddenRows(t *testing.T) {
	f := oneSheet(t, func(s *sheetFixture) {
		s.row(0, 0, "s", 1.5, 42, true, xdate{2024, 2, 29}, xdateTime{1950, 6, 1, 13, 30}).
			row(2, 1, 7).
			hide(2)
	})
	g := mustGrid(t, f, 100)
	if g.Height() != 3 {
		t.Fatalf("the blank sheet row 2 is kept as an empty grid row: height %d", g.Height())
	}
	if !slices.Equal(g.RowNumbers, []int{1, 2, 3}) {
		t.Errorf("row numbers = %v", g.RowNumbers)
	}
	checks := []struct {
		col  int
		kind Kind
		text string
	}{
		{0, KindString, "s"},
		{1, KindNumber, "1.5"},
		{2, KindNumber, "42"},
		{3, KindBool, "true"},
		{4, KindDate, "2024-02-29"},
		{5, KindDateTime, "1950-06-01 13:30"}, // pre-1970 survives
	}
	for _, c := range checks {
		got := g.Cell(0, c.col)
		if got.Kind != c.kind || got.Text != c.text {
			t.Errorf("cell %d = %v %q, want %v %q", c.col, got.Kind, got.Text, c.kind, c.text)
		}
	}
	if !g.Cell(1, 0).IsEmpty() {
		t.Error("row 2 should be empty")
	}
	if !g.Hidden[2] {
		t.Error("row 3 should be hidden")
	}
}

func TestExcelSerialDates(t *testing.T) {
	tests := []struct {
		serial   float64
		date1904 bool
		want     time.Time
	}{
		{1, false, time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)},
		{61, false, time.Date(1900, 3, 1, 0, 0, 0, 0, time.UTC)}, // Lotus 1900 leap bug
		{45294.5, false, time.Date(2024, 1, 3, 12, 0, 0, 0, time.UTC)},
		{1, true, time.Date(1904, 1, 2, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		got, ok := excelToDateTime(tc.serial, tc.date1904)
		if !ok || !got.Equal(tc.want) {
			t.Errorf("excelToDateTime(%v, %v) = %v, want %v", tc.serial, tc.date1904, got, tc.want)
		}
	}
}

func TestDateFormatClassification(t *testing.T) {
	tests := []struct {
		id     int
		format string
		want   temporal
	}{
		{164, "yyyy-mm-dd", dateOnly},
		{164, "[$-409]mmmm d, yyyy;@", dateOnly},
		{164, "m/d/yy h:mm", dateTime},
		{164, "[h]:mm:ss", timeOnly},
		{164, "#,##0.00", notTemporal},
		{164, `"$"#,##0_);[Red]("$"#,##0)`, notTemporal},
		{164, "0.00%", notTemporal},
		{14, "", dateOnly}, // built-in id without a format string
	}
	for _, tc := range tests {
		if got := classifyFormat(tc.id, true, tc.format); got != tc.want {
			t.Errorf("classifyFormat(%d, %q) = %v, want %v", tc.id, tc.format, got, tc.want)
		}
	}
}

func requireInvalid(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error containing %q", contains)
	}
	if apperr.KindOf(err) != apperr.KindInvalid {
		t.Fatalf("expected an invalid-input error, got %T %v", err, err)
	}
	if !strings.Contains(err.Error(), contains) {
		t.Fatalf("error %q does not contain %q", err, contains)
	}
}

func TestLegacyXlsIsRejectedClearly(t *testing.T) {
	f := filepath.Join(t.TempDir(), "old.xls")
	if err := os.WriteFile(f, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1, 0, 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Sheets(f)
	requireInvalid(t, err, ".xls")
}

func TestSignatureChecks(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small")
	other := filepath.Join(dir, "other")
	_ = os.WriteFile(small, []byte("PK"), 0o600)
	_ = os.WriteFile(other, []byte("hello, world"), 0o600)
	requireInvalid(t, CheckSignature(small), "too small")
	requireInvalid(t, CheckSignature(other), "doesn't look like an .xlsx")
}

func TestCheckWorkbookCapsTheUncompressedSize(t *testing.T) {
	f := handmadeXlsx(t, filepath.Join(t.TempDir(), "big.xlsx"),
		`<row r="1">`+inlineCell("A1", strings.Repeat("a", 4<<20))+`</row>`, "")
	if err := CheckWorkbook(f, 64<<20); err != nil {
		t.Fatalf("within the cap: %v", err)
	}
	err := CheckWorkbook(f, 1<<20)
	if apperr.KindOf(err) != apperr.KindTooLarge || !strings.Contains(err.Error(), "more than 1 MiB") {
		t.Fatalf("got %v", err)
	}
}

// The budget is for the whole workbook: entries that each fit can still exceed it together.
func TestCheckWorkbookCountsEveryEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "two.xlsx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{"a.xml", "b.xml"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.Repeat([]byte("a"), 600<<10)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := CheckWorkbook(path, 1200<<10); err != nil {
		t.Fatalf("exactly at the cap: %v", err)
	}
	err = CheckWorkbook(path, 1<<20)
	if apperr.KindOf(err) != apperr.KindTooLarge || !strings.Contains(err.Error(), "more than 1 MiB") {
		t.Fatalf("got %v", err)
	}
}

func TestHostileMergeCoveringTheWholeSheetStaysCheap(t *testing.T) {
	var rows strings.Builder
	for r := 1; r <= 2000; r++ {
		n := strconv.Itoa(r)
		rows.WriteString(`<row r="` + n + `">` + inlineCell("A"+n, "a"+n) + numCell("B"+n, float64(r)) + `</row>`)
	}
	f := handmadeXlsx(t, filepath.Join(t.TempDir(), "bomb.xlsx"), rows.String(),
		`<mergeCells count="1"><mergeCell ref="A1:XFD1048576"/></mergeCells>`)
	start := time.Now()
	g := mustGrid(t, f, 100)
	if len(g.Merges) != 1 || g.Merges[0].LastCol != MaxColumns-1 {
		t.Fatalf("merges = %v, want one clamped to the column cap", g.Merges)
	}
	p := mustPreview(t, f, Options{})
	if len(p.Columns) == 0 {
		t.Fatal("no columns")
	}
	w, _ := mustWrite(t, f, Options{Sheet: nullInt(0), Range: nullString("A1:B"), HeaderRows: nullInt(0)}, nil)
	if w.Rows != 2000 {
		t.Errorf("rows = %d, want 2000", w.Rows)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestAbsurdRowNumbersAreRejected(t *testing.T) {
	for _, r := range []string{"2000000000", "99999999999", "0", "x"} {
		f := handmadeXlsx(t, filepath.Join(t.TempDir(), "rows.xlsx"),
			`<row r="1">`+inlineCell("A1", "a")+`</row><row r="`+r+`">`+inlineCell("A2", "b")+`</row>`, "")
		_, err := ReadGrid(f, 0, 100)
		requireInvalid(t, err, "invalid row number")
	}
}

func TestStackedDuplicateAndOverlappingMergesAreHandled(t *testing.T) {
	rows := `<row r="1">` + inlineCell("A1", "a") + `</row><row r="2">` + inlineCell("A2", "b") + `</row>`
	dup := "<mergeCells>" + strings.Repeat(`<mergeCell ref="A1:XFD2"/>`, 5000) + "</mergeCells>"
	f := handmadeXlsx(t, filepath.Join(t.TempDir(), "dup.xlsx"), rows, dup)
	if n := len(mustGrid(t, f, 10).Merges); n != 1 {
		t.Errorf("duplicates collapse: got %d merges", n)
	}

	g := handmadeXlsx(t, filepath.Join(t.TempDir(), "overlap.xlsx"), rows,
		`<mergeCells><mergeCell ref="A1:C2"/><mergeCell ref="B1:D2"/></mergeCells>`)
	_, err := DetectLayout(mustGrid(t, g, 10))
	requireInvalid(t, err, "overlapping merged cells")
}

func TestTooManyMergesAreRejected(t *testing.T) {
	var m strings.Builder
	m.WriteString("<mergeCells>")
	for i := 0; i <= MaxMerges; i++ {
		m.WriteString(`<mergeCell ref="A1:B1"/>`)
	}
	m.WriteString("</mergeCells>")
	f := handmadeXlsx(t, filepath.Join(t.TempDir(), "many.xlsx"), `<row r="1">`+inlineCell("A1", "a")+`</row>`, m.String())
	_, err := ReadGrid(f, 0, 10)
	requireInvalid(t, err, "more than 100000 merged ranges")
}

func TestFormulaResultsAreTypedByTheirCachedValue(t *testing.T) {
	f := handmadeXlsx(t, filepath.Join(t.TempDir(), "f.xlsx"), `<row r="1">`+
		`<c r="A1" t="str"><f>A2&amp;"x"</f><v>abc</v></c>`+
		`<c r="B1"><f>1+1</f><v>2</v></c>`+
		`<c r="C1" t="e"><f>NA()</f><v>#N/A</v></c>`+
		`<c r="D1" t="e"><v>#DIV/0!</v></c>`+
		`<c r="E1" t="b"><f>TRUE()</f><v>1</v></c>`+
		`<c r="F1" s="0"/>`+
		`</row>`, "")
	g := mustGrid(t, f, 10)
	want := []struct {
		kind Kind
		text string
	}{{KindString, "abc"}, {KindNumber, "2"}, {KindString, "#N/A"}, {KindError, "#DIV/0!"}, {KindNumber, "1"}, {KindEmpty, ""}}
	for c, w := range want {
		if got := g.Cell(0, c); got.Kind != w.kind || got.Text != w.text {
			t.Errorf("cell %d = %v %q, want %v %q", c, got.Kind, got.Text, w.kind, w.text)
		}
	}
	if g.Width != 6 {
		t.Errorf("width = %d: trailing styled empty cells count", g.Width)
	}
}

func TestCellsBeyondTheColumnCapAreDropped(t *testing.T) {
	f := handmadeXlsx(t, filepath.Join(t.TempDir(), "wide.xlsx"),
		`<row r="1">`+inlineCell("A1", "a")+inlineCell("ZZZZZZZZ1", "far")+`</row>`, "")
	g := mustGrid(t, f, 10)
	if g.Width != MaxColumns || g.Cell(0, 0).Text != "a" {
		t.Errorf("width = %d, first = %q", g.Width, g.Cell(0, 0).Text)
	}
}
