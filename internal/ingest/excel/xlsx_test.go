package excel

import (
	"archive/zip"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v6"
)

// Test fixtures: .xlsx files built in memory from parts, so tests need no spreadsheet writer.

const (
	contentTypesXML = `<?xml version="1.0" encoding="UTF-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>
%s</Types>`
	rootRelsXML = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`
	worksheetXML = `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>%s</sheetData>%s</worksheet>`
)

func writeZip(t testing.TB, file string, parts map[string]string) string {
	t.Helper()
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range slices.Sorted(maps.Keys(parts)) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(parts[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

// handmadeXlsx builds a one-sheet workbook from raw sheet XML, to test files a normal writer would never
// produce (hostile or broken).
func handmadeXlsx(t testing.TB, file, sheetData, mergeCells string) string {
	return writeZip(t, file, map[string]string{
		"[Content_Types].xml": fmt.Sprintf(contentTypesXML,
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`+"\n"),
		"_rels/.rels": rootRelsXML,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets><sheet name="S" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`,
		"xl/styles.xml": `<?xml version="1.0" encoding="UTF-8"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellXfs count="1"><xf numFmtId="0"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml": fmt.Sprintf(worksheetXML, sheetData, mergeCells),
	})
}

// inlineCell is an inline-string cell, e.g. inlineCell("A1", "x").
func inlineCell(ref, text string) string {
	return `<c r="` + ref + `" t="inlineStr"><is><t>` + text + `</t></is></c>`
}

func numCell(ref string, v float64) string {
	return `<c r="` + ref + `"><v>` + javaDouble(v) + `</v></c>`
}

// javaDouble writes a double the way common spreadsheet writers do: "1.0", "12.5".
func javaDouble(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e7 {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// xdate and xdateTime mark fixture values written as Excel serial numbers with a date format.
type (
	xdate     struct{ y, m, d int }
	xdateTime struct{ y, m, d, h, mi int }
)

// xlsx builds workbooks for fixtures: 0-based rows and columns.
type xlsx struct {
	sheets []*sheetFixture
}

type sheetFixture struct {
	name   string
	cells  map[int]map[int]any
	merges []string
	hidden map[int]bool
}

func (x *xlsx) sheet(name string) *sheetFixture {
	s := &sheetFixture{name: name, cells: map[int]map[int]any{}, hidden: map[int]bool{}}
	x.sheets = append(x.sheets, s)
	return s
}

// row writes values starting at (row, col); nil leaves a cell empty.
func (s *sheetFixture) row(row, col int, values ...any) *sheetFixture {
	for i, v := range values {
		if v == nil {
			continue
		}
		if s.cells[row] == nil {
			s.cells[row] = map[int]any{}
		}
		s.cells[row][col+i] = v
	}
	return s
}

func (s *sheetFixture) merge(r1, c1, r2, c2 int) *sheetFixture {
	s.merges = append(s.merges, ColumnLetters(c1)+strconv.Itoa(r1+1)+":"+ColumnLetters(c2)+strconv.Itoa(r2+1))
	return s
}

func (s *sheetFixture) hide(row int) *sheetFixture {
	s.hidden[row] = true
	return s
}

func serial(t time.Time) string {
	days := t.Sub(time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)).Hours() / 24
	return strconv.FormatFloat(days, 'f', -1, 64)
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func (x *xlsx) write(t testing.TB, file string) string {
	t.Helper()
	var strs []string
	index := map[string]int{}
	parts := map[string]string{"_rels/.rels": rootRelsXML}
	var overrides, sheetsXML, relsXML strings.Builder
	for i, s := range x.sheets {
		var data strings.Builder
		rows := slices.Sorted(maps.Keys(s.cells))
		for r := range s.hidden {
			if s.cells[r] == nil {
				rows = append(rows, r)
			}
		}
		slices.Sort(rows)
		for _, r := range rows {
			fmt.Fprintf(&data, `<row r="%d"`, r+1)
			if s.hidden[r] {
				data.WriteString(` hidden="true"`)
			}
			data.WriteString(">")
			for _, c := range slices.Sorted(maps.Keys(s.cells[r])) {
				ref := ColumnLetters(c) + strconv.Itoa(r+1)
				switch v := s.cells[r][c].(type) {
				case string:
					n, ok := index[v]
					if !ok {
						n = len(strs)
						index[v] = n
						strs = append(strs, v)
					}
					fmt.Fprintf(&data, `<c r="%s" t="s"><v>%d</v></c>`, ref, n)
				case int:
					fmt.Fprintf(&data, `<c r="%s"><v>%d</v></c>`, ref, v)
				case float64:
					fmt.Fprintf(&data, `<c r="%s"><v>%s</v></c>`, ref, javaDouble(v))
				case bool:
					b := 0
					if v {
						b = 1
					}
					fmt.Fprintf(&data, `<c r="%s" t="b"><v>%d</v></c>`, ref, b)
				case xdate:
					fmt.Fprintf(&data, `<c r="%s" s="1"><v>%s</v></c>`, ref,
						serial(time.Date(v.y, time.Month(v.m), v.d, 0, 0, 0, 0, time.UTC)))
				case xdateTime:
					fmt.Fprintf(&data, `<c r="%s" s="2"><v>%s</v></c>`, ref,
						serial(time.Date(v.y, time.Month(v.m), v.d, v.h, v.mi, 0, 0, time.UTC)))
				default:
					t.Fatalf("unsupported fixture value %T", v)
				}
			}
			data.WriteString("</row>")
		}
		merges := ""
		if len(s.merges) > 0 {
			merges = fmt.Sprintf(`<mergeCells count="%d">`, len(s.merges))
			for _, m := range s.merges {
				merges += `<mergeCell ref="` + m + `"/>`
			}
			merges += "</mergeCells>"
		}
		parts[fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1)] = fmt.Sprintf(worksheetXML, data.String(), merges)
		fmt.Fprintf(&overrides, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`+"\n", i+1)
		fmt.Fprintf(&sheetsXML, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, xmlEscape(s.name), i+1, i+1)
		fmt.Fprintf(&relsXML, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
	}
	var sst strings.Builder
	fmt.Fprintf(&sst, `<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="%d" uniqueCount="%d">`, len(strs), len(strs))
	for _, s := range strs {
		fmt.Fprintf(&sst, `<si><t xml:space="preserve">%s</t></si>`, xmlEscape(s))
	}
	sst.WriteString("</sst>")
	parts["xl/sharedStrings.xml"] = sst.String()
	overrides.WriteString(`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>`)
	parts["[Content_Types].xml"] = fmt.Sprintf(contentTypesXML, overrides.String())
	parts["xl/workbook.xml"] = `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><workbookPr date1904="false"/><sheets>` + sheetsXML.String() + `</sheets></workbook>`
	parts["xl/_rels/workbook.xml.rels"] = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + relsXML.String() +
		`<Relationship Id="rIdS" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rIdT" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/></Relationships>`
	parts["xl/styles.xml"] = `<?xml version="1.0" encoding="UTF-8"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<numFmts count="2"><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/><numFmt numFmtId="165" formatCode="yyyy-mm-dd hh:mm:ss"/></numFmts>
<cellXfs count="3"><xf numFmtId="0"/><xf numFmtId="164" applyNumberFormat="1"/><xf numFmtId="165" applyNumberFormat="1"/></cellXfs></styleSheet>`
	return writeZip(t, file, parts)
}

// oneSheet writes a workbook with a single sheet "S" built by fn.
func oneSheet(t testing.TB, fn func(s *sheetFixture)) string {
	t.Helper()
	var x xlsx
	fn(x.sheet("S"))
	return x.write(t, filepath.Join(t.TempDir(), "f.xlsx"))
}

func mustGrid(t testing.TB, file string, maxRows int) Grid {
	t.Helper()
	g, err := ReadGrid(file, 0, maxRows)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func mustPreview(t testing.TB, file string, opts Options) PreviewResult {
	t.Helper()
	p, err := previewFile(file, opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func previewFile(file string, opts Options) (PreviewResult, error) {
	g, err := ReadGrid(file, 0, SampleRows)
	if err != nil {
		return PreviewResult{}, err
	}
	sheets, err := Sheets(file)
	if err != nil {
		return PreviewResult{}, err
	}
	return Preview(g, sheets, 0, opts)
}

// mustWrite writes the sheet with resolved options and returns the output lines.
func mustWrite(t testing.TB, file string, opts Options, choices []ColumnChoice) (Written, []string) {
	t.Helper()
	g := mustGrid(t, file, 10)
	var out strings.Builder
	w, err := Write(file, 0, opts, choices, &out, g.Merges, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return w, strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
}

func columnNamesOf(cols []Column) []string {
	var out []string
	for _, c := range cols {
		out = append(out, c.Name)
	}
	return out
}

func columnTypesOf(cols []Column) []ColumnType {
	var out []ColumnType
	for _, c := range cols {
		out = append(out, c.Inferred)
	}
	return out
}

func nullInt(v int) null.Int          { return null.IntFrom(int64(v)) }
func nullString(v string) null.String { return null.StringFrom(v) }
func nullBool(v bool) null.Bool       { return null.BoolFrom(v) }

func itoa(i int) string { return strconv.Itoa(i) }
