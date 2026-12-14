package excel

import (
	"slices"
	"strconv"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
)

// layout is where a table is: its areas and the header rows at the top of the first.
type layout struct {
	areas      []Range
	headerRows int
}

func preview(grid Grid, sheets []SheetInfo, sheet int, opts Options) (PreviewResult, error) {
	candidates, err := detect(grid)
	if err != nil {
		return PreviewResult{}, err
	}
	var notes []string
	lay, err := resolveLayout(grid, candidates, opts, &notes)
	if err != nil {
		return PreviewResult{}, err
	}

	// Section labels: "auto" turns them on when the sample has at least two.
	sections := opts.sections()
	if !opts.SectionRows.Valid && !opts.isRaw() {
		var dry counter
		noop := func(int, []Cell, string, bool) (bool, error) { return true, nil }
		if _, err := runGrid(grid, lay, opts, noop, &dry); err != nil {
			return PreviewResult{}, err
		}
		sections = dry.get("section label rows") >= 2
	}
	effective := opts
	effective.Sheet = null.IntFrom(int64(sheet))
	effective.Range = null.StringFrom(formatRanges(lay.areas))
	effective.HeaderRows = null.IntFrom(int64(lay.headerRows))
	effective.SectionRows = null.BoolFrom(sections)

	first := lay.areas[0]
	profiles := make([]profile, first.Width())
	var previewRows [][]Cell
	var previewSections []null.String
	var previewRowNumbers []int
	sampled := 0
	var stats, totalsLike counter
	sink := func(row int, cells []Cell, section string, hasSection bool) (bool, error) {
		if word := footerWord(cells); word != "" {
			// group case-insensitively, keep the first spelling seen for display
			key := word
			for _, k := range totalsLike.keys {
				if strings.EqualFold(k, word) {
					key = k
					break
				}
			}
			totalsLike.add(key, 1)
		}
		for c, cell := range cells {
			profiles[c].add(cell)
		}
		if len(previewRows) < PreviewRows {
			previewRows = append(previewRows, cells)
			previewSections = append(previewSections, null.NewString(section, hasSection))
			previewRowNumbers = append(previewRowNumbers, row)
		}
		sampled++
		return true, nil
	}
	header, err := runGrid(grid, lay, effective, sink, &stats)
	if err != nil {
		return PreviewResult{}, err
	}
	for _, what := range stats.keys {
		if what == "section label rows" && !effective.sections() {
			continue
		}
		n := stats.get(what)
		label := what
		if n == 1 {
			label = strings.ReplaceAll(what, "rows", "row")
		}
		notes = append(notes, strconv.Itoa(n)+" "+label)
	}
	// Subtotal-like rows inside the data would double-count; suggest skipping them rather than guessing.
	for _, word := range totalsLike.keys {
		n := totalsLike.get(word)
		verb := " rows start"
		if n == 1 {
			verb = " row starts"
		}
		notes = append(notes, strconv.Itoa(n)+verb+" with '"+word+
			"' and look like subtotals: add it to 'Skip rows starting with' to leave them out")
	}

	names := columnLettersOf(first)
	if !opts.isRaw() {
		names = columnNames(header, first)
	}
	var columns []Column
	if effective.rowNumber() {
		columns = append(columns, Column{
			Key: RowKey, Name: "_row", Inferred: TypeInt64, NonEmpty: sampled,
			Summary: "sheet row number", Examples: []string{},
		})
	}
	if effective.sections() {
		labelled := 0
		examples := []string{}
		for _, s := range previewSections {
			if !s.Valid {
				continue
			}
			labelled++
			if len(examples) < 3 && !slices.Contains(examples, s.String) {
				examples = append(examples, s.String)
			}
		}
		columns = append(columns, Column{
			Key: SectionKey, Name: "section", Inferred: TypeString, NonEmpty: labelled,
			Summary: "section label above the rows", Examples: examples,
		})
	}
	var kept []int
	for c, name := range names {
		p := &profiles[c]
		if p.nonEmpty() == 0 && !opts.isRaw() {
			notes = append(notes, "Column "+ColumnLetters(first.FirstCol+c)+" ("+name+") is empty and was left out")
			continue
		}
		kept = append(kept, c)
		t := TypeString
		if !opts.isRaw() {
			t = p.inferred()
		}
		examples := p.examples
		if examples == nil {
			examples = []string{}
		}
		columns = append(columns, Column{
			Key: ColumnLetters(first.FirstCol + c), Name: name, Inferred: t,
			NonEmpty: p.nonEmpty(), Nulls: p.nulls(), Errors: p.errors(), Summary: p.summary(), Examples: examples,
		})
	}
	extra := 0
	if effective.rowNumber() {
		extra++
	}
	if effective.sections() {
		extra++
	}
	rows := make([][]null.String, 0, len(previewRows))
	for r, cells := range previewRows {
		var out []null.String
		if effective.rowNumber() {
			out = append(out, null.StringFrom(strconv.Itoa(previewRowNumbers[r])))
		}
		if effective.sections() {
			out = append(out, previewSections[r])
		}
		for i, c := range kept {
			out = append(out, columns[i+extra].Inferred.convert(cells[c]).text())
		}
		rows = append(rows, out)
	}
	return PreviewResult{
		Sheets:          sheets,
		Sheet:           sheet,
		Resolved:        effective,
		Candidates:      candidates,
		Columns:         columns,
		Rows:            rows,
		SampledDataRows: sampled,
		SampleIsPartial: grid.Truncated,
		SheetLastRow:    grid.LastRow,
		Notes:           notes,
	}, nil
}

func resolveLayout(grid Grid, candidates []Candidate, opts Options, notes *[]string) (layout, error) {
	if opts.isRaw() {
		width := max(1, grid.Width)
		return layout{areas: []Range{{FirstRow: 1, FirstCol: 0, LastCol: width - 1}}}, nil
	}
	if opts.Range.Valid && !isBlank(opts.Range.String) {
		areas, err := checkedAreas(opts.Range.String)
		if err != nil {
			return layout{}, err
		}
		header := 1
		for _, c := range candidates {
			if c.Range().FirstRow == areas[0].FirstRow {
				header = c.HeaderRows
				break
			}
		}
		return layout{areas: areas, headerRows: opts.headerRowsOr(header)}, nil
	}
	if len(candidates) == 0 {
		*notes = append(*notes, "No table found on this sheet")
		return layout{
			areas:      []Range{{FirstRow: 1, FirstCol: 0, LastCol: max(0, grid.Width-1)}},
			headerRows: opts.headerRowsOr(0),
		}, nil
	}
	best := candidates[0]
	*notes = append(*notes, best.Notes...)
	return layout{areas: best.Areas, headerRows: opts.headerRowsOr(best.HeaderRows)}, nil
}

func checkedAreas(text string) ([]Range, error) {
	areas, err := parseRanges(text)
	if err != nil {
		return nil, err
	}
	if len(areas) == 0 {
		return nil, apperr.Invalid("No range given")
	}
	width := areas[0].Width()
	for _, a := range areas {
		if a.Width() != width {
			return nil, apperr.Invalid("All ranges must have the same number of columns (%s has %d, %s has %d).",
				areas[0], width, a, a.Width())
		}
	}
	return areas, nil
}

// newReaders makes one reader per area; later areas compare rows with the first area's header to drop
// repeats.
func newReaders(areas []Range, headerRows int, opts Options, merges []Merge, sinks func(i int) regionSink) ([]*regionReader, error) {
	var readers []*regionReader
	for i, area := range areas {
		var firstHeader func() []Cell
		h := headerRows
		if i > 0 {
			firstHeader = readers[0].lastHeader
			h = 0
		}
		r, err := newRegionReader(area, h, opts, merges, firstHeader, sinks(i))
		if err != nil {
			return nil, err
		}
		readers = append(readers, r)
	}
	return readers, nil
}

// runGrid feeds the sampled grid through each area in turn (keeping area order) and returns the first
// area's header.
func runGrid(grid Grid, lay layout, opts Options, sink regionSink, stats *counter) ([][]Cell, error) {
	readers, err := newReaders(lay.areas, lay.headerRows, opts, grid.Merges, func(int) regionSink { return sink })
	if err != nil {
		return nil, err
	}
	for _, reader := range readers {
		expected := 1
		for r, cells := range grid.Rows {
			rowNum := grid.RowNumbers[r]
			ok, err := reader.acceptGap(expected, rowNum)
			if err != nil {
				return nil, err
			}
			if !ok {
				break
			}
			if ok, err = reader.accept(rowNum, grid.Hidden[r], cells); err != nil {
				return nil, err
			} else if !ok {
				break
			}
			expected = rowNum + 1
		}
		for _, k := range reader.stats.keys {
			stats.add(k, reader.stats.get(k))
		}
	}
	return readers[0].header, nil
}

func columnLettersOf(r Range) []string {
	var out []string
	for c := r.FirstCol; c <= r.LastCol; c++ {
		out = append(out, ColumnLetters(c))
	}
	return out
}
