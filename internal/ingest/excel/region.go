package excel

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// regionSink receives one data row with the current section label ("" = none, hasSection false); it
// returns false to stop reading.
type regionSink func(sheetRow int, cells []Cell, section string, hasSection bool) (bool, error)

// regionReader is the row pipeline shared by preview, profiling and the actual import, for one
// rectangular area. Feed it every sheet row in order; it applies merges, splits off header rows, applies
// the row rules (excluded rows and cells, skipped prefixes, repeated headers, section labels) and hands
// data rows, restricted to the area's columns, to a sink.
type regionReader struct {
	rng           Range
	headerRows    int
	opts          Options
	merges        *mergeFiller
	sink          regionSink
	excludedRows  rowSet
	excludedCells []Range
	skipPrefixes  []string
	// headerForRepeats is the header row a data row is compared with to spot repeats (this area's, or
	// the first area's).
	headerForRepeats func() []Cell

	header     [][]Cell
	stats      counter
	section    string
	hasSection bool
	blankRun   int
	done       bool
	dataRows   int
}

// newRegionReader: headerForRepeats nil = use this area's own last header row.
func newRegionReader(rng Range, headerRows int, opts Options, merges []Merge, headerForRepeats func() []Cell, sink regionSink) (*regionReader, error) {
	excludedRows, err := parseRowSet(opts.ExcludeRows.String)
	if err != nil {
		return nil, err
	}
	excludedCells, err := parseRanges(opts.ExcludeCells.String)
	if err != nil {
		return nil, err
	}
	if !opts.fill() {
		merges = nil
	}
	r := &regionReader{
		rng:           rng,
		headerRows:    headerRows,
		opts:          opts,
		merges:        newMergeFiller(merges, rng.FirstCol, rng.LastCol),
		sink:          sink,
		excludedRows:  excludedRows,
		excludedCells: excludedCells,
		skipPrefixes:  opts.skipPrefixes(),
	}
	r.headerForRepeats = headerForRepeats
	if r.headerForRepeats == nil {
		r.headerForRepeats = r.lastHeader
	}
	return r, nil
}

func (r *regionReader) lastHeader() []Cell {
	if len(r.header) == 0 {
		return nil
	}
	return r.header[len(r.header)-1]
}

// accept feeds the next sheet row through the pipeline; false once no further rows are wanted.
func (r *regionReader) accept(sheetRow int, hidden bool, cells []Cell) (bool, error) {
	if r.done {
		return false, nil
	}
	filled, err := r.merges.apply(sheetRow-1, cells) // merges must see rows above the range too
	if err != nil {
		return false, err
	}
	if sheetRow < r.rng.FirstRow {
		return true, nil
	}
	if !r.rng.openEnded() && sheetRow > r.rng.LastRow {
		r.done = true
		return false, nil
	}
	slice := r.slice(filled)
	if sheetRow < r.rng.FirstRow+r.headerRows {
		r.header = append(r.header, slice)
		return true, nil
	}
	if hidden && r.opts.skipHidden() {
		return r.count("hidden rows skipped")
	}
	if r.excludedRows.contains(sheetRow) {
		return r.count("rows excluded")
	}
	if len(r.excludedCells) > 0 {
		r.blankOut(sheetRow, slice)
	}
	if isBlankRow(slice) {
		r.blankRun++
		if r.opts.stopAfterBlank() > 0 && r.blankRun >= r.opts.stopAfterBlank() {
			r.done = true
			return false, nil
		}
		if r.opts.skipBlank() {
			return true, nil
		}
	} else {
		r.blankRun = 0
		if len(r.skipPrefixes) > 0 && r.startsWithSkipped(slice) {
			return r.count("rows skipped by their first word")
		}
		if r.opts.repeatedHeaders() && r.repeatsHeader(slice) {
			return r.count("repeated header rows skipped")
		}
		if isLabelRow(slice) {
			r.stats.add("section label rows", 1)
			if r.opts.sections() {
				r.section, r.hasSection = firstText(slice)
				return true, nil
			}
		}
	}
	r.dataRows++
	more, err := r.sink(sheetRow, slice, r.section, r.hasSection)
	if err != nil {
		return false, err
	}
	if !more {
		r.done = true
		return false, nil
	}
	return true, nil
}

// acceptGap feeds sheet rows that never appear physically (gaps). They still count as blank for
// stop-after-N-blank rows and as (blank) header rows; when skipping them can change nothing, the gap is
// jumped in one step.
func (r *regionReader) acceptGap(fromRow, toRowExclusive int) (bool, error) {
	row := max(fromRow, 1)
	if row < r.rng.FirstRow {
		row = min(r.rng.FirstRow, toRowExclusive) // nothing to do above the range
	}
	for row < toRowExclusive {
		if r.done {
			return false, nil
		}
		dataRegion := row >= r.rng.FirstRow+r.headerRows
		if dataRegion && r.opts.skipBlank() && r.opts.stopAfterBlank() == 0 {
			if !r.rng.openEnded() && toRowExclusive-1 > r.rng.LastRow {
				r.done = true
				return false, nil
			}
			return true, nil // blank, skipped, and can't trigger a stop
		}
		if ok, err := r.accept(row, false, nil); !ok || err != nil {
			return false, err
		}
		row++
	}
	return true, nil
}

func (r *regionReader) count(what string) (bool, error) {
	r.stats.add(what, 1)
	return true, nil
}

func (r *regionReader) blankOut(sheetRow int, slice []Cell) {
	for _, x := range r.excludedCells {
		if sheetRow < x.FirstRow || (!x.openEnded() && sheetRow > x.LastRow) {
			continue
		}
		for c := max(x.FirstCol, r.rng.FirstCol); c <= min(x.LastCol, r.rng.LastCol); c++ {
			slice[c-r.rng.FirstCol] = emptyCell
		}
	}
}

func (r *regionReader) startsWithSkipped(slice []Cell) bool {
	t, ok := firstText(slice)
	if !ok {
		return false
	}
	l := lower(strip(t))
	for _, p := range r.skipPrefixes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// repeatsHeader: at least 80% of the header's non-empty cells reappear, case-insensitively, in the same
// columns.
func (r *regionReader) repeatsHeader(slice []Cell) bool {
	h := r.headerForRepeats()
	if h == nil {
		return false
	}
	named, same := 0, 0
	for c := 0; c < min(len(h), len(slice)); c++ {
		if h[c].IsEmpty() {
			continue
		}
		named++
		if strings.EqualFold(strip(slice[c].Text), strip(h[c].Text)) {
			same++
		}
	}
	return named > 0 && float64(same) >= max(1, math.Ceil(0.8*float64(named)))
}

// isLabelRow: one text value alone in a row of a table at least three columns wide is a section label.
func isLabelRow(slice []Cell) bool {
	if len(slice) < 3 {
		return false
	}
	nonEmpty := 0
	var only Cell
	for _, c := range slice {
		if !c.IsEmpty() {
			nonEmpty++
			only = c
		}
	}
	return nonEmpty == 1 && only.Kind == KindString
}

func firstText(cells []Cell) (string, bool) {
	for _, c := range cells {
		if !c.IsEmpty() {
			return strip(c.Text), true
		}
	}
	return "", false
}

func (r *regionReader) slice(cells []Cell) []Cell {
	out := make([]Cell, r.rng.Width())
	for c := range out {
		if src := r.rng.FirstCol + c; src < len(cells) {
			out[c] = cells[src]
		}
	}
	return out
}

func isBlankRow(cells []Cell) bool {
	for _, c := range cells {
		if !c.IsEmpty() {
			return false
		}
	}
	return true
}

var spaceRun = regexp.MustCompile(`[ \t\n\v\f\r]+`)

// columnNames builds names from the header rows: parts joined by spaces, blanks become column_X,
// duplicates get _2, _3…
func columnNames(header [][]Cell, rng Range) []string {
	var names []string
	seen := map[string]int{}
	for c := 0; c < rng.Width(); c++ {
		var parts []string
		for _, row := range header {
			t := ""
			if c < len(row) {
				t = strip(spaceRun.ReplaceAllString(row[c].Text, " "))
			}
			if t != "" && (len(parts) == 0 || parts[len(parts)-1] != t) {
				parts = append(parts, t)
			}
		}
		name := "column_" + ColumnLetters(rng.FirstCol+c)
		if len(parts) > 0 {
			name = strings.Join(parts, " ")
		}
		if unitLen(name) > 120 {
			name = truncateUnits(name, 120)
		}
		key := lower(name)
		seen[key]++
		n := seen[key]
		if n > 1 {
			var candidate string
			for {
				candidate = name + "_" + strconv.Itoa(n)
				n++
				if _, taken := seen[lower(candidate)]; !taken {
					break
				}
			}
			seen[key] = n - 1
			seen[lower(candidate)] = 1
			name = candidate
		}
		names = append(names, name)
	}
	return names
}
