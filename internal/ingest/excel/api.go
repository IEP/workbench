// Package excel reads .xlsx workbooks without a spreadsheet library: it finds the tables in messy sheets
// (titles, notes, merged headers, totals, gaps), profiles their columns into DuckDB types and streams
// the rows out as JSON arrays, one per line.
//
// Errors meant for the user (a file that isn't a readable workbook, bad options) are *apperr.Error with
// KindInvalid (KindTooLarge for the size cap); anything else is an I/O failure.
package excel

import (
	"io"

	"github.com/guregu/null/v6"
)

const (
	// SampleRows is how many sheet rows a preview grid holds.
	SampleRows = 2000
	// PreviewRows is how many data rows a preview shows.
	PreviewRows = 50
	// MaxRows caps the rows one import writes.
	MaxRows = 10_000_000
	// RowKey is the column key of the generated sheet-row-number column.
	RowKey = "_row"
	// SectionKey is the column key of the generated section-label column.
	SectionKey = "_section"

	// MaxColumns caps the columns considered (XFD = 16384 is Excel's own maximum).
	MaxColumns = 1024
	// MaxSheetRows is Excel's own row limit. Row numbers come from the file, so anything larger is a
	// malformed or hostile file.
	MaxSheetRows = 1_048_576
	// MaxMerges caps the merged ranges of one sheet.
	MaxMerges = 100_000
)

// SheetInfo is one sheet of a workbook, in workbook order.
type SheetInfo struct {
	Index  int
	Name   string
	Hidden bool
}

// Merge is a merged range in 0-based sheet coordinates (inclusive).
type Merge struct {
	FirstRow, LastRow, FirstCol, LastCol int
}

// Grid is a rectangular, 0-based view of (part of) a sheet. Rows[r][c] is always set (an empty Cell
// when the sheet has nothing there); RowNumbers[r] is the 1-based sheet row it came from and Hidden[r]
// flags hidden rows. Truncated is true when the sheet has more rows than were read; LastRow is the
// sheet's last (1-based) row number either way.
type Grid struct {
	Sheet      string
	Rows       [][]Cell
	RowNumbers []int
	Hidden     []bool
	Width      int
	Merges     []Merge
	Truncated  bool
	LastRow    int
}

// Options says how to read a sheet. Every field is optional; an unset value means "detect" or the
// documented default.
type Options struct {
	// Sheet is the 0-based sheet index (default: the sheet with the largest table).
	Sheet null.Int
	// Range is one or more A1 ranges, e.g. "B4:E200" or "B4:F20, B30:F55"; open-ended "B4:E" runs to the
	// end (default: best detected table). Ranges must have the same width; the first one's header names
	// the columns and the rest are appended.
	Range null.String
	// HeaderRows is the number of header rows at the top of the first range, 0 = none (default: detected).
	HeaderRows null.Int
	// SkipBlankRows drops rows that are empty within the range (default true).
	SkipBlankRows null.Bool
	// StopAfterBlankRows ends the table after this many consecutive blank rows, 0 = never (default 0).
	StopAfterBlankRows null.Int
	// SkipHiddenRows drops rows hidden in Excel (default false).
	SkipHiddenRows null.Bool
	// FillMerged gives every cell of a merged range the merged value (default true).
	FillMerged null.Bool
	// Raw ignores layout: every column as text named A, B, C… plus the source row (default false).
	Raw null.Bool
	// IncludeRowNumber adds a _row column with the sheet row number (default false; true in raw mode).
	IncludeRowNumber null.Bool
	// ExcludeRows lists sheet rows to drop, e.g. "10-12, 25, 300-" (default none).
	ExcludeRows null.String
	// ExcludeCells lists ranges whose cells become empty (NULL), e.g. "D10:F12" (default none).
	ExcludeCells null.String
	// SkipRowsStartingWith drops rows whose first non-empty cell starts with one of these words,
	// case-insensitively (e.g. Subtotal, Jumlah) (default none).
	SkipRowsStartingWith []string
	// SkipRepeatedHeaders drops rows that repeat the header, e.g. after page breaks (default true).
	SkipRepeatedHeaders null.Bool
	// SectionRows turns rows holding a single label (e.g. "Region: North") into a section column filled
	// onto the rows below (default: on when the sheet has at least two such rows).
	SectionRows null.Bool
}

// Candidate is a suggested table: one or more areas (several when same-header tables are combined), the
// header rows at the top of the first area, and why it was picked.
type Candidate struct {
	Areas      []Range
	HeaderRows int
	DataRows   int
	Score      float64
	Notes      []string
}

// Column is one output column of a preview. Key is the source column letter (stable across header
// edits), or RowKey / SectionKey.
type Column struct {
	Key      string
	Name     string
	Inferred ColumnType
	NonEmpty int
	Nulls    int
	Errors   int
	Summary  string
	Examples []string
}

// PreviewResult is what a preview found: the options with every "detect" resolved, the layout
// candidates, the profiled columns and the first rows as they would import (null = NULL).
type PreviewResult struct {
	Sheets          []SheetInfo
	Sheet           int
	Resolved        Options
	Candidates      []Candidate
	Columns         []Column
	Rows            [][]null.String
	SampledDataRows int
	SampleIsPartial bool
	SheetLastRow    int
	Notes           []string
}

// ColumnChoice is a user's decision for one column (by key): its name ("" = keep), type ("" = inferred)
// and whether to keep it.
type ColumnChoice struct {
	Key     string
	Name    string
	Type    ColumnType
	Include bool
}

// OutputColumn is one column of the written rows, in order.
type OutputColumn struct {
	Name     string
	Type     ColumnType
	Nullable bool
}

// ColumnCount counts something per output column (by name), in first-seen order.
type ColumnCount struct {
	Column string
	N      int
}

// Written describes an import's output. Nullified counts non-empty cells that didn't fit their column's
// type; Markers counts missing-value markers (like [c], .., n/a) imported as NULL.
type Written struct {
	Columns   []OutputColumn
	Rows      int64
	Nullified []ColumnCount
	Markers   []ColumnCount
}

// CheckWorkbook is the upload guard: it rejects legacy .xls, encrypted and non-zip files, then inflates
// every entry once and counts the bytes actually produced (declared sizes in the zip directory are
// attacker-controlled), failing as soon as maxUncompressed is passed.
func CheckWorkbook(path string, maxUncompressed int64) error {
	return checkWorkbook(path, maxUncompressed)
}

// CheckSignature rejects legacy .xls, encrypted workbooks and non-spreadsheets with a clear message.
func CheckSignature(path string) error {
	return checkSignature(path)
}

// Sheets lists the workbook's sheets.
func Sheets(path string) ([]SheetInfo, error) {
	return readSheets(path)
}

// ReadGrid reads up to maxRows rows of a sheet into a grid (for layout detection and preview). The rest
// of the sheet is still parsed, not stored: merged ranges come after the rows in the sheet XML, and it
// gives the sheet's real last row number.
func ReadGrid(path string, sheet, maxRows int) (Grid, error) {
	return readGrid(path, sheet, maxRows)
}

// DetectLayout suggests where the tables are in a grid, best first.
func DetectLayout(grid Grid) ([]Candidate, error) {
	return detect(grid)
}

// Preview detects the layout of a sampled grid, resolves opts against it and profiles the sample.
func Preview(grid Grid, sheets []SheetInfo, sheet int, opts Options) (PreviewResult, error) {
	return preview(grid, sheets, sheet, opts)
}

// Write streams the sheet twice: once to profile every row (so inferred types hold for all data, not
// just the preview sample), once to write a positional JSON array per row to out (column names never
// travel through JSON keys, so any header text works; decimals are JSON strings, so no digit is lost to
// a reader parsing numbers as doubles). opts must be resolved (PreviewResult.Resolved);
// merges come from the preview's grid, which already read the whole sheet. A table made of several
// areas buffers all but the first in files under tempDir ("" for the system default) until it's written.
func Write(path string, sheet int, opts Options, choices []ColumnChoice, out io.Writer, merges []Merge, tempDir string) (Written, error) {
	return write(path, sheet, opts, choices, out, merges, tempDir)
}

// ColumnTypes lists every type a column can be given, in display order.
func ColumnTypes() []ColumnType {
	return []ColumnType{TypeString, TypeInt64, TypeFloat64, TypeDecimal, TypeBool, TypeDate, TypeDateTime}
}

// Cell is the cell at grid row r, column c (empty beyond the row's end).
func (g Grid) Cell(r, c int) Cell { return cellAt(g.Rows[r], c) }

// Height is the number of grid rows.
func (g Grid) Height() int { return len(g.Rows) }
