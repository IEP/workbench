package ingest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/excel"
	"github.com/IEP/workbench/internal/ingest/tabular"
)

// Spreadsheets are read by the server itself (package excel): the preview works on a sampled grid of
// the sheet, the commit streams the whole sheet to JSON lines in the workspace's staging directory,
// which the workspace's DuckDB loads with each column cast to its planned type.

// checkWorkbook is the upload guard against non-workbooks and zip bombs.
func checkWorkbook(path string, maxUncompressed int64) error {
	if err := excel.CheckWorkbook(path, maxUncompressed); err != nil {
		if _, ok := apperr.As(err); ok {
			return err
		}
		return apperr.Invalid("This doesn't look like a valid .xlsx workbook.")
	}
	return nil
}

// workbookError keeps the excel package's user-facing errors and explains I/O failures.
func workbookError(err error) error {
	if _, ok := apperr.As(err); ok {
		return err
	}
	return apperr.Invalid("Could not read the workbook: %v", err)
}

func (s *Service) previewExcel(d entities.ImportDraft, path string, opts Options) (Preview, error) {
	sheets, err := excel.Sheets(path)
	if err != nil {
		return Preview{}, workbookError(err)
	}
	if len(sheets) == 0 {
		return Preview{}, apperr.Invalid("The workbook has no sheets")
	}
	sheet, err := s.pickSheet(d.ID, path, sheets, opts)
	if err != nil {
		return Preview{}, err
	}
	grid, err := s.grids.get(d.ID, path, sheet)
	if err != nil {
		return Preview{}, workbookError(err)
	}
	p, err := excel.Preview(grid, sheets, sheet, excelOptions(opts))
	if err != nil {
		return Preview{}, workbookError(err)
	}
	declared, typeNotes, err := excelDeclared(p.Columns, opts)
	if err != nil {
		return Preview{}, err
	}
	cols := make([]Column, len(p.Columns))
	for i, c := range p.Columns {
		typ := string(c.Inferred)
		if t, ok := declared[c.Key]; ok {
			typ = string(t)
		}
		cols[i] = Column{
			Key: c.Key, Name: c.Name, Type: typ, Detected: string(c.Inferred), NonEmpty: null.IntFrom(int64(c.NonEmpty)),
			Nulls: null.IntFrom(int64(c.Nulls)), Errors: null.IntFrom(int64(c.Errors)),
			Summary: null.NewString(c.Summary, c.Summary != ""), Examples: c.Examples,
		}
	}
	infos := make([]Sheet, len(sheets))
	for i, sh := range sheets {
		infos[i] = Sheet{Index: sh.Index, Name: sh.Name, Hidden: sh.Hidden}
	}
	candidates := make([]Candidate, len(p.Candidates))
	for i, c := range p.Candidates {
		candidates[i] = Candidate{Range: c.Label(), HeaderRows: c.HeaderRows, DataRows: c.DataRows, Notes: c.Notes}
	}
	suggested := SuggestTableName(d.FileName)
	if len(sheets) > 1 {
		suggested = SuggestTableName(withoutExtension(d.FileName) + "_" + grid.Sheet)
	}
	types := excel.ColumnTypes()
	choices := make([]string, len(types))
	for i, t := range types {
		choices[i] = string(t)
	}
	resolved := fromExcel(p.Resolved)
	resolved.TypeDetection, resolved.Schema = opts.TypeDetection, opts.Schema
	return Preview{
		DraftID: d.ID, Kind: "file", FileName: d.FileName, Format: string(XLSX), SizeBytes: d.SizeBytes,
		Options: resolved, Sheets: infos, Candidates: candidates, Columns: cols, Rows: p.Rows,
		SampledRows: null.IntFrom(int64(p.SampledDataRows)), Partial: p.SampleIsPartial, Notes: append(p.Notes, typeNotes...),
		SuggestedTable: suggested, TypeChoices: choices,
	}, nil
}

// pickSheet is the chosen sheet, or the best one.
func (s *Service) pickSheet(draftID, path string, sheets []excel.SheetInfo, opts Options) (int, error) {
	if !opts.Sheet.Valid {
		return s.bestSheet(draftID, path, sheets)
	}
	sheet := int(opts.Sheet.Int64)
	if sheet < 0 || sheet >= len(sheets) {
		return 0, apperr.Invalid("No sheet number %d", sheet+1)
	}
	return sheet, nil
}

// bestSheet is the visible sheet (among the first ten) whose best detected table scores highest:
// covers and notes lose.
func (s *Service) bestSheet(draftID, path string, sheets []excel.SheetInfo) (int, error) {
	best := sheets[0].Index
	var visible []excel.SheetInfo
	for _, sh := range sheets {
		if !sh.Hidden {
			visible = append(visible, sh)
		}
	}
	if len(visible) > 0 {
		best = visible[0].Index
	}
	bestScore := -1.0
	for _, sh := range visible[:min(10, len(visible))] {
		grid, err := s.grids.get(draftID, path, sh.Index)
		if err != nil {
			return 0, workbookError(err)
		}
		candidates, err := excel.DetectLayout(grid)
		if err != nil {
			return 0, workbookError(err)
		}
		score := 0.0
		if len(candidates) > 0 {
			score = candidates[0].Score
		}
		if score > bestScore {
			best, bestScore = sh.Index, score
		}
	}
	return best, nil
}

// loadExcel creates table from the sheet, with the options resolved exactly as the preview did, and
// returns warnings about values imported as NULL.
func (s *Service) loadExcel(ctx context.Context, ses *duck.Session, d entities.ImportDraft, path string, opts Options,
	choices []tabular.Choice, table string,
) ([]string, error) {
	sheets, err := excel.Sheets(path)
	if err != nil {
		return nil, workbookError(err)
	}
	if len(sheets) == 0 {
		return nil, apperr.Invalid("The workbook has no sheets")
	}
	sheet, err := s.pickSheet(d.ID, path, sheets, opts)
	if err != nil {
		return nil, err
	}
	grid, err := s.grids.get(d.ID, path, sheet)
	if err != nil {
		return nil, workbookError(err)
	}
	p, err := excel.Preview(grid, sheets, sheet, excelOptions(opts))
	if err != nil {
		return nil, workbookError(err)
	}
	declared, _, err := excelDeclared(p.Columns, opts)
	if err != nil {
		return nil, err
	}
	excelChoices := make([]excel.ColumnChoice, 0, len(choices)+len(declared))
	chosen := map[string]bool{}
	// The output names of the columns whose type the schema declares: a value that doesn't fit fails the
	// import (a type chosen per column makes it NULL).
	strict := map[string]excel.ColumnType{}
	nameOf := func(key, chosenName string) string {
		if strings.TrimSpace(chosenName) != "" {
			return strings.TrimSpace(chosenName)
		}
		if i := slices.IndexFunc(p.Columns, func(c excel.Column) bool { return c.Key == key }); i >= 0 {
			return p.Columns[i].Name
		}
		return key
	}
	for _, c := range choices {
		t, err := excelType(c.Type.String)
		if err != nil {
			return nil, err
		}
		if d, ok := declared[c.Key]; ok && (t == "" || t == d) {
			t = d
			strict[nameOf(c.Key, c.Name.String)] = d
		}
		chosen[c.Key] = true
		excelChoices = append(excelChoices, excel.ColumnChoice{Key: c.Key, Name: c.Name.String, Type: t, Include: c.Included()})
	}
	for _, c := range p.Columns {
		if t, ok := declared[c.Key]; ok && !chosen[c.Key] {
			strict[c.Name] = t
			excelChoices = append(excelChoices, excel.ColumnChoice{Key: c.Key, Type: t, Include: true})
		}
	}

	st, err := s.staging.Reserve(d.WorkspaceID, "rows.jsonl")
	if err != nil {
		return nil, err
	}
	out, err := os.OpenFile(st.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("write workbook rows: %w", err)
	}
	defer func() {
		if err := os.Remove(st.Path); err != nil {
			s.log.Warn("remove workbook rows", "path", st.Path, "err", err)
		}
	}()
	written, err := excel.Write(path, sheet, p.Resolved, excelChoices, out, grid.Merges, filepath.Dir(st.Path))
	if cerr := out.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("write workbook rows: %w", cerr)
	}
	if err != nil {
		return nil, workbookError(err)
	}
	// A declared type takes no misfit, and no missing-value marker (n/a, .., [c]) either: they'd be
	// NULL, which a schema rules out just as in delimited text.
	for _, c := range written.Nullified {
		if t, ok := strict[c.Column]; ok && t != excel.TypeString {
			return nil, apperr.Invalid("Column '%s': %d value%s didn't fit %s, the type the schema declares", c.Column, c.N, plural(c.N), t.SQL())
		}
	}
	for _, c := range written.Markers {
		if t, ok := strict[c.Column]; ok && t != excel.TypeString {
			return nil, apperr.Invalid("Column '%s': %d missing-value marker%s (like n/a, .., [c]) where the schema declares %s", c.Column, c.N, plural(c.N), t.SQL())
		}
	}
	names := map[string]bool{}
	for _, col := range written.Columns {
		lower := strings.ToLower(col.Name)
		if names[lower] {
			return nil, apperr.Invalid("Duplicate column name '%s'", col.Name)
		}
		names[lower] = true
	}
	if _, err := ses.Exec(ctx, excelSQL(table, written.Columns, st.Path)); err != nil {
		return nil, tabular.SourceError(err, "Import failed: ", nil)
	}

	var warnings []string
	for _, c := range written.Nullified {
		if c.N > 1 {
			warnings = append(warnings, fmt.Sprintf("%d values in '%s' didn't fit its type and were imported as NULL.", c.N, c.Column))
		} else {
			warnings = append(warnings, fmt.Sprintf("%d value in '%s' didn't fit its type and was imported as NULL.", c.N, c.Column))
		}
	}
	for _, c := range written.Markers {
		plural := ""
		if c.N > 1 {
			plural = "s"
		}
		warnings = append(warnings, fmt.Sprintf("%d missing-value marker%s (like [c], .., n/a) in '%s' imported as NULL.", c.N, plural, c.Column))
	}
	return warnings, nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// excelDeclared is the type each preview column gets from the type options, by key: declared in the
// schema (by header name, else column letter; kept when it is the inferred type too, since a declared
// type is checked strictly), or text under detection none. Spreadsheets always profile a sample, so detection full only adds a note.
func excelDeclared(cols []excel.Column, opts Options) (map[string]excel.ColumnType, []string, error) {
	text := opts.Text()
	mode, err := text.Detection()
	if err != nil {
		return nil, nil, err
	}
	schema, err := text.ParsedSchema()
	if err != nil {
		return nil, nil, err
	}
	var notes []string
	if mode == tabular.DetectFull {
		notes = append(notes, fmt.Sprintf("Spreadsheet column types are detected from the first %d rows, then checked on every row as it is imported.", excel.SampleRows))
	}
	out := map[string]excel.ColumnType{}
	if mode == tabular.DetectNone {
		for _, c := range cols {
			if c.Key != excel.RowKey {
				out[c.Key] = excel.TypeString
			}
		}
	}
	for _, f := range schema {
		i := slices.IndexFunc(cols, func(c excel.Column) bool { return c.Name == f.Name })
		if i < 0 {
			i = slices.IndexFunc(cols, func(c excel.Column) bool {
				return strings.EqualFold(c.Name, f.Name) || strings.EqualFold(c.Key, f.Name)
			})
		}
		if i < 0 {
			names := make([]string, 0, len(cols))
			for _, c := range cols {
				names = append(names, c.Name)
			}
			return nil, nil, apperr.Invalid("Column '%s' in the schema isn't in the sheet (its columns: %s)", f.Name, strings.Join(names, ", "))
		}
		key := cols[i].Key
		if f.Type == "" {
			delete(out, key) // AUTO: the inferred type, even under detection none
			continue
		}
		t, err := excelType(f.Type)
		if err != nil {
			return nil, nil, err
		}
		out[key] = t
	}
	return out, notes, nil
}

// excelType is a column type for spreadsheets: an import type (or a name ParseColumnType knows); a
// DECIMAL of any precision is the spreadsheet decimal.
func excelType(t string) (excel.ColumnType, error) {
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(t)), "DECIMAL(") {
		return excel.TypeDecimal, nil
	}
	return excel.ParseColumnType(t)
}

// excelSQL creates table from the written rows: each line a JSON array, its values already converted
// to their column's type (decimals as strings, so the cast is exact).
func excelSQL(table string, cols []excel.OutputColumn, rowsFile string) string {
	exprs := make([]string, len(cols))
	for i, col := range cols {
		exprs[i] = "CAST(json->>" + strconv.Itoa(i) + " AS " + col.Type.SQL() + ") AS " + duck.Ident(col.Name)
	}
	return "CREATE TABLE " + duck.Ident(table) + " AS SELECT " + strings.Join(exprs, ", ") +
		" FROM read_ndjson_objects(" + duck.String(rowsFile) + ")"
}

func excelOptions(o Options) excel.Options {
	return excel.Options{
		Sheet: o.Sheet, Range: o.Range, HeaderRows: o.HeaderRows, SkipBlankRows: o.SkipBlankRows,
		StopAfterBlankRows: o.StopAfterBlankRows, SkipHiddenRows: o.SkipHiddenRows, FillMerged: o.FillMerged, Raw: o.Raw,
		IncludeRowNumber: o.IncludeRowNumber, ExcludeRows: o.ExcludeRows, ExcludeCells: o.ExcludeCells,
		SkipRowsStartingWith: o.SkipRowsStartingWith, SkipRepeatedHeaders: o.SkipRepeatedHeaders, SectionRows: o.SectionRows,
	}
}

func fromExcel(e excel.Options) Options {
	return Options{
		Sheet: e.Sheet, Range: e.Range, HeaderRows: e.HeaderRows, SkipBlankRows: e.SkipBlankRows,
		StopAfterBlankRows: e.StopAfterBlankRows, SkipHiddenRows: e.SkipHiddenRows, FillMerged: e.FillMerged, Raw: e.Raw,
		IncludeRowNumber: e.IncludeRowNumber, ExcludeRows: e.ExcludeRows, ExcludeCells: e.ExcludeCells,
		SkipRowsStartingWith: e.SkipRowsStartingWith, SkipRepeatedHeaders: e.SkipRepeatedHeaders, SectionRows: e.SectionRows,
	}
}
