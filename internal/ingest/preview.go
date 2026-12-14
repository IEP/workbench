package ingest

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/guregu/null/v6"
)

// Preview is what a draft will import: the detected layout, columns and sample rows.
type Preview struct {
	DraftID string
	// file | url | s3 | postgresql | mysql; remote kinds are snapshots that can be refreshed.
	Kind     string
	FileName string
	// csv | tsv | jsonl | parquet | xlsx | postgresql | mysql
	Format    string
	SizeBytes int64
	// The options as applied, detected values filled in.
	Options    Options
	Sheets     []Sheet
	Candidates []Candidate
	Columns    []Column
	Rows       [][]null.String
	// Spreadsheets: data rows profiled for the preview.
	SampledRows null.Int
	// The preview shows only part of the source: a file with more rows than the preview, a sheet with
	// more rows than the sampled grid, or any S3 or database source (read with a LIMIT).
	Partial        bool
	Notes          []string
	SuggestedTable string
	TypeChoices    []string
	// The options can't be applied (the draft itself is fine).
	Error null.String
}

// Column is one source column as it will be imported.
type Column struct {
	// Stable id of the source column (the sheet column letter for spreadsheets, the source name
	// otherwise).
	Key  string
	Name string
	// DuckDB type the column gets unless the user picks another: declared by the schema or the type
	// detection, else Detected.
	Type string
	// The type detected from the data.
	Detected string
	// Profile counts, known for spreadsheets only.
	NonEmpty null.Int
	Nulls    null.Int
	// Cells that don't fit the type (they become NULL).
	Errors   null.Int
	Summary  null.String
	Examples []string
}

// Sheet is one sheet of an uploaded workbook, in workbook order; hidden sheets are listed too.
type Sheet struct {
	Index  int
	Name   string
	Hidden bool
}

// Candidate is a table detected on a sheet.
type Candidate struct {
	Range      string
	HeaderRows int
	DataRows   int
	Notes      []string
}

// failedPreview is a draft whose source couldn't be read with these options: the user adjusts them
// and retries.
func failedPreview(draftID, kind, fileName, format string, size int64, opts Options, suggested, msg string) Preview {
	return Preview{
		DraftID: draftID, Kind: kind, FileName: fileName, Format: format, SizeBytes: size, Options: opts,
		SuggestedTable: suggested, Error: null.StringFrom(msg),
	}
}

var (
	extension  = regexp.MustCompile(`\.[^.]*$`)
	nonIdent   = regexp.MustCompile(`[^a-z0-9_]+`)
	edgeUnders = regexp.MustCompile(`^_+|_+$`)
)

// withoutExtension drops a file name's last extension.
func withoutExtension(name string) string { return extension.ReplaceAllString(name, "") }

// SuggestTableName turns a file name into a table name: "Sales Q1 2024.xlsx" → "sales_q1_2024".
func SuggestTableName(fileName string) string {
	s := strings.ToLower(withoutExtension(fileName))
	s = edgeUnders.ReplaceAllString(nonIdent.ReplaceAllString(s, "_"), "")
	if s == "" {
		s = "data"
	}
	if !unicode.IsLetter(rune(s[0])) {
		s = "t_" + s
	}
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}
