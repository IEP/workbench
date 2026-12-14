package excel

import (
	"slices"
	"strconv"
	"strings"
)

// Layout detection suggests where the tables are in a messy sheet. It only suggests: every choice it
// makes (range, header rows, where the data ends) is shown to the user and can be overridden.
//
//  1. Merged cells are filled, then the sheet is cut into runs of consecutive non-blank rows and each
//     run into pieces separated by fully empty columns (side-by-side tables).
//  2. In each piece the header row is the best-scoring of its first rows: well filled, unique, and above
//     columns whose cells look different (text above numbers/dates). Rows above it (titles, notes) are
//     left out.
//  3. A piece below a table, over the same columns and without its own header, continues that table
//     (data with blank gaps).
//  4. A trailing "Total"/"Notes"/"Source" row is cut off the end.

const (
	maxHeaderSearch = 6
	maxGapRows      = 20
)

type piece struct{ r1, r2, c1, c2 int }

type building struct {
	r1, r2, c1, c2 int
	header         *header
	gaps           int
}

func detect(grid Grid) ([]Candidate, error) {
	m, err := filledRows(grid)
	if err != nil {
		return nil, err
	}
	height := len(m)
	// 1. runs of non-blank rows, split into pieces by empty columns
	var pieces []piece
	for r := 0; r < height; {
		if isBlankRow(m[r]) {
			r++
			continue
		}
		start := r
		for r < height && !isBlankRow(m[r]) {
			r++
		}
		pieces = append(pieces, splitColumns(m, start, r-1)...)
	}
	// 2/3. header detection, then vertical continuation of gapped data
	var tables []*building
	for _, p := range pieces {
		above := alignedAbove(tables, p)
		// Data resumes after a gap: its first row has the types of the table's columns (a date under
		// dates…).
		if above != nil && looksLikeData(m, p, above) {
			above.extend(p)
			continue
		}
		h := findHeader(m, p)
		if h == nil && above != nil {
			above.extend(p)
			continue
		}
		tables = append(tables, newBuilding(p, h))
	}
	// 4. footers, scoring
	var out []Candidate
	var kept []*building
	for _, t := range tables {
		if c, ok := t.candidate(m, grid); ok {
			out = append(out, c)
			kept = append(kept, t)
		}
	}
	// 5. tables with the same header (stacked per region/month, or side by side) are also offered
	// combined
	if c, ok := combineSameHeader(m, kept, out); ok {
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b Candidate) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	return out, nil
}

func newBuilding(p piece, h *header) *building {
	b := &building{header: h, r1: p.r1, r2: p.r2, c1: p.c1, c2: p.c2}
	if h != nil {
		b.r1 = h.row - (h.rows - 1)
	}
	return b
}

func (b *building) extend(p piece) {
	if p.r1 > b.r2+1 {
		b.gaps++
	}
	b.r2 = max(b.r2, p.r2)
	b.c1 = min(b.c1, p.c1)
	b.c2 = max(b.c2, p.c2)
}

func (b *building) headerRows() int {
	if b.header == nil {
		return 0
	}
	return b.header.rows
}

func plural(n int, word string) string {
	if n > 1 {
		return word + "s"
	}
	return word
}

func (b *building) candidate(m [][]Cell, grid Grid) (Candidate, bool) {
	var notes []string
	headerRows := b.headerRows()
	dataStart := b.r1 + headerRows
	last := b.r2
	// trailing footer rows: totals, and notes/sources/citations (often merged across the table)
	cut := 0
	firstCut := ""
	for last >= dataStart && (isFooter(m[last], b.c1, b.c2) || noteRow(m[last], b.c1, b.c2)) {
		firstCut, _ = firstTextIn(m[last], b.c1, b.c2)
		cut++
		last--
		for last >= dataStart && isBlankRow(m[last]) {
			last--
		}
	}
	if cut == 1 {
		notes = append(notes, "Left out row "+
			strconv.Itoa(grid.RowNumbers[last+1+countBlank(m, last+1, b.c1, b.c2)])+" ("+firstCut+")")
	} else if cut > 1 {
		notes = append(notes, "Left out "+strconv.Itoa(cut)+" note/total rows at the end")
	}
	dataRows := 0
	for i := dataStart; i <= last; i++ {
		if !blankRowIn(m[i], b.c1, b.c2) {
			dataRows++
		}
	}
	if dataRows == 0 {
		return Candidate{}, false
	}
	width := b.c2 - b.c1 + 1
	if width == 1 && dataRows == 1 {
		return Candidate{}, false // a lone cell: title, note or stray value
	}
	if b.header == nil && titleOnly(m, b.r1, last, b.c1, b.c2) {
		return Candidate{}, false // merged titles / notes
	}
	if b.header == nil {
		notes = append(notes, "No header row found; columns are named by letter")
	}
	if headerRows > 1 {
		notes = append(notes, strconv.Itoa(headerRows)+" header rows combined")
	}
	if b.gaps > 0 {
		notes = append(notes, "Includes data after "+strconv.Itoa(b.gaps)+" blank "+plural(b.gaps, "gap"))
	}
	if b.r1 > 0 {
		notes = append(notes, "Skipped "+strconv.Itoa(b.r1)+" "+plural(b.r1, "row")+" above the table")
	}
	// Open-ended when the table reaches the end of what we sampled (the real sheet may continue).
	reachesEnd := grid.Truncated && last >= len(m)-1
	rng := Range{FirstRow: grid.RowNumbers[b.r1], FirstCol: b.c1, LastCol: b.c2}
	if !reachesEnd {
		rng.LastRow = grid.RowNumbers[last]
	}
	score := float64(dataRows) * float64(width)
	if b.header == nil {
		score *= 0.5
	}
	return Candidate{Areas: []Range{rng}, HeaderRows: headerRows, DataRows: dataRows, Score: score, Notes: notes}, true
}

// combineSameHeader offers the largest group of tables whose (last) header rows read the same as one
// combined candidate.
func combineSameHeader(m [][]Cell, tables []*building, candidates []Candidate) (Candidate, bool) {
	var keys []string
	byHeader := map[string][]int{}
	for i, t := range tables {
		if t.header == nil {
			continue
		}
		var key strings.Builder
		h := m[t.r1+t.header.rows-1]
		for c := t.c1; c <= t.c2; c++ {
			key.WriteString(lower(strip(cellAt(h, c).Text)))
			key.WriteByte(1)
		}
		k := key.String()
		if _, ok := byHeader[k]; !ok {
			keys = append(keys, k)
		}
		byHeader[k] = append(byHeader[k], i)
	}
	var group []int
	for _, k := range keys { // first largest group wins
		if g := byHeader[k]; len(g) > 1 && len(g) > len(group) {
			group = g
		}
	}
	if group == nil {
		return Candidate{}, false
	}
	var areas []Range
	dataRows := 0
	score := 0.0
	headerRowsOfGroup := candidates[group[0]].HeaderRows
	for _, i := range group {
		c := candidates[i]
		r := c.Range()
		// later areas start at their last header row, which the reader drops as a repeated header
		if len(areas) > 0 && c.HeaderRows > 1 {
			r.FirstRow += c.HeaderRows - 1
		}
		areas = append(areas, r)
		dataRows += c.DataRows
		score += c.Score
	}
	// read in sheet order: top to bottom, then left to right
	slices.SortStableFunc(areas, func(a, b Range) int {
		if a.FirstRow != b.FirstRow {
			return a.FirstRow - b.FirstRow
		}
		return a.FirstCol - b.FirstCol
	})
	return Candidate{
		Areas:      areas,
		HeaderRows: headerRowsOfGroup,
		DataRows:   dataRows,
		Score:      score * 1.01,
		Notes: []string{"Combines " + strconv.Itoa(len(group)) +
			" tables with the same header; their repeated headers are skipped"},
	}, true
}

// alignedAbove is the nearest table above this piece, over (roughly) the same columns and within a few
// blank rows.
func alignedAbove(tables []*building, p piece) *building {
	for i := len(tables) - 1; i >= 0; i-- {
		t := tables[i]
		if p.r1-t.r2-1 > maxGapRows {
			continue
		}
		overlap := min(t.c2, p.c2) - max(t.c1, p.c1) + 1
		width := p.c2 - p.c1 + 1
		if float64(overlap) >= 0.6*float64(width) && p.c1 >= t.c1-1 && p.c2 <= t.c2+1 {
			return t
		}
	}
	return nil
}

func dateLike(k Kind) Kind {
	if k == KindDateTime {
		return KindDate
	}
	return k
}

// looksLikeData: the piece's first row matches the table's column types in at least 60% (and 2+) of its
// cells.
func looksLikeData(m [][]Cell, p piece, t *building) bool {
	row := m[p.r1]
	dataStart := t.r1 + t.headerRows()
	nonEmpty, matches, typedMatches := 0, 0, 0
	for c := p.c1; c <= p.c2; c++ {
		x := cellAt(row, c)
		if x.IsEmpty() {
			continue
		}
		nonEmpty++
		if c < t.c1 || c > t.c2 {
			continue
		}
		dominant, ok := dominantKind(m, dataStart, t.r2, c)
		k := dateLike(x.Kind)
		if ok && dominant == k {
			matches++
			if k != KindString {
				typedMatches++
			}
		}
	}
	// Text matching text proves little (a header looks like text data); require a typed match too.
	return typedMatches >= 1 && matches >= 2 && float64(matches) >= 0.6*float64(nonEmpty)
}

func splitColumns(m [][]Cell, r1, r2 int) []piece {
	width := 0
	for r := r1; r <= r2; r++ {
		width = max(width, len(m[r]))
	}
	used := make([]bool, width)
	for r := r1; r <= r2; r++ {
		for c, x := range m[r] {
			if !x.IsEmpty() {
				used[c] = true
			}
		}
	}
	var out []piece
	for c := 0; c < width; {
		if !used[c] {
			c++
			continue
		}
		start := c
		for c < width && used[c] {
			c++
		}
		// trim rows that are blank within this column band
		a, b := r1, r2
		for a <= b && blankRowIn(m[a], start, c-1) {
			a++
		}
		for b >= a && blankRowIn(m[b], start, c-1) {
			b--
		}
		if a > b {
			continue
		}
		p := piece{r1: a, r2: b, c1: start, c2: c - 1}
		// A single empty spacer column next to a one-column band, over the same rows, is a gap inside
		// one table rather than two tables side by side.
		if len(out) > 0 {
			prev := out[len(out)-1]
			oneGap := p.c1-prev.c2 == 2
			prevNarrow, pieceNarrow := prev.c1 == prev.c2, p.c1 == p.c2
			// the one-column side's rows lie within the other side's rows
			var within bool
			if pieceNarrow {
				within = p.r1 >= prev.r1 && p.r2 <= prev.r2
			} else {
				within = prevNarrow && prev.r1 >= p.r1 && prev.r2 <= p.r2
			}
			if oneGap && within {
				out[len(out)-1] = piece{r1: min(prev.r1, p.r1), r2: max(prev.r2, p.r2), c1: prev.c1, c2: p.c2}
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func filledRows(g Grid) ([][]Cell, error) {
	f := newMergeFiller(g.Merges, 0, MaxColumns-1)
	out := make([][]Cell, len(g.Rows))
	for r, row := range g.Rows {
		filled, err := f.apply(g.RowNumbers[r]-1, row)
		if err != nil {
			return nil, err
		}
		out[r] = filled
	}
	return out, nil
}
