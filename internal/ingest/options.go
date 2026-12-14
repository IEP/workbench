package ingest

import (
	"encoding/json"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/ingest/tabular"
)

// Options are what the user can shape in an import preview. Spreadsheet fields apply to .xlsx, text
// fields to CSV/TSV, type fields to CSV/TSV, JSON lines and .xlsx. Unset means "detect" or the default.
// Drafts keep them as JSON.
type Options struct {
	// Spreadsheets: the 0-based sheet.
	Sheet null.Int `json:"sheet"`
	// Spreadsheets: A1 range, or several same-width areas ("B4:F20, B30:F55").
	Range              null.String `json:"range"`
	HeaderRows         null.Int    `json:"headerRows"`
	SkipBlankRows      null.Bool   `json:"skipBlankRows"`
	StopAfterBlankRows null.Int    `json:"stopAfterBlankRows"`
	SkipHiddenRows     null.Bool   `json:"skipHiddenRows"`
	FillMerged         null.Bool   `json:"fillMerged"`
	// Every column as text.
	Raw              null.Bool `json:"raw"`
	IncludeRowNumber null.Bool `json:"includeRowNumber"`
	// Row numbers to leave out: "10-12, 25".
	ExcludeRows null.String `json:"excludeRows"`
	// Cell ranges to blank out: "D10:F12".
	ExcludeCells null.String `json:"excludeCells"`
	// Rows whose first cell starts with one of these words ("Subtotal"); nil is unset.
	SkipRowsStartingWith []string  `json:"skipRowsStartingWith"`
	SkipRepeatedHeaders  null.Bool `json:"skipRepeatedHeaders"`
	// Single-label rows ("Region: North") become a `section` column.
	SectionRows null.Bool `json:"sectionRows"`
	// CSV/TSV: lines above the header.
	SkipRows  null.Int    `json:"skipRows"`
	HasHeader null.Bool   `json:"hasHeader"`
	Delimiter null.String `json:"delimiter"`
	// CSV/TSV, JSON lines and spreadsheets: how undeclared column types are found (sample | full | none;
	// spreadsheets always profile a sample) and the declared ones (see tabular.ParseSchema).
	TypeDetection null.String `json:"typeDetection"`
	Schema        null.String `json:"schema"`
}

// Text is the delimited-text part.
func (o Options) Text() tabular.Text {
	return tabular.Text{
		SkipRows: o.SkipRows, HasHeader: o.HasHeader, Delimiter: o.Delimiter, TypeDetection: o.TypeDetection, Schema: o.Schema,
	}
}

// WithText replaces the delimited-text part.
func (o Options) WithText(t tabular.Text) Options {
	o.SkipRows, o.HasHeader, o.Delimiter = t.SkipRows, t.HasHeader, t.Delimiter
	o.TypeDetection, o.Schema = t.TypeDetection, t.Schema
	return o
}

// marshal is the options as stored on a draft. Options holds only strings, numbers, booleans and a
// string list, so encoding can't fail.
func (o Options) marshal() []byte {
	b, _ := json.Marshal(o)
	return b
}

// storedOptions reads a draft's options; nothing stored (or anything unreadable) means the defaults.
func storedOptions(b []byte) Options {
	var o Options
	_ = json.Unmarshal(b, &o)
	return o
}
