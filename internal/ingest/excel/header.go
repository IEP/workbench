package excel

import "math"

// header is a detected header: its last row (grid index), how many rows it spans upward, and its score.
type header struct {
	row, rows int
	score     float64
}

// findHeader is the best header row within the first rows of a piece, or nil if none is convincing.
func findHeader(m [][]Cell, p piece) *header {
	width := p.c2 - p.c1 + 1
	var best *header
	// Notes, links and titles stacked directly on top of the header (no blank row between) are sparse:
	// start the header search at the first well-filled row so a long preamble can't hide the header.
	start := p.r1
	for start < p.r2 && float64(filledIn(m[start], p.c1, p.c2)) < max(2, math.Ceil(0.5*float64(width))) {
		start++
	}
	for r := start; r <= min(p.r2-1, start+maxHeaderSearch-1); r++ {
		s := headerScore(m, r, p)
		if s >= 2.0 && (best == nil || s > best.score+0.25) {
			best = &header{row: r, rows: 1, score: s}
		}
	}
	if best == nil {
		// Numeric headers (years, codes): a fully filled, unique first row over at least two rows of
		// data whose values look like years.
		if p.r2 > p.r1 && yearLikeRow(m[p.r1], p.c1, p.c2) &&
			float64(filledIn(m[p.r1], p.c1, p.c2)) >= 0.6*float64(width) {
			return &header{row: p.r1, rows: 1, score: 2.0}
		}
		return nil
	}
	// Multi-row headers. Downward: a group row ("2023 | 2024") also sits above data, so the
	// best-scoring row may be the top of the header; following all-text, header-like rows belong to it.
	last := best.row
	for last+1 < p.r2 && last-best.row < 2 && headerLike(m[last+1], p) && headerScore(m, last+1, p) >= 2.0 {
		last++
	}
	// Upward: a text row repeated by a horizontal merge right above the header.
	top := best.row
	for top-1 >= p.r1 && last-top < 2 && headerLike(m[top-1], p) && hasRepeats(m[top-1], p.c1, p.c2) {
		top--
	}
	return &header{row: last, rows: last - top + 1, score: best.score}
}

// headerLike: an all-text row, at least half filled, that isn't a merged title; a candidate for joining
// a multi-row header.
func headerLike(row []Cell, p piece) bool {
	width := p.c2 - p.c1 + 1
	return allText(row, p.c1, p.c2) && !titleRow(row, p.c1, p.c2) && float64(filledIn(row, p.c1, p.c2)) >= 0.5*float64(width)
}

func headerScore(m [][]Cell, r int, p piece) float64 {
	width := p.c2 - p.c1 + 1
	row := m[r]
	nonEmpty := filledIn(row, p.c1, p.c2)
	if float64(nonEmpty) < max(1, math.Ceil(0.5*float64(width))) {
		return 0
	}
	if nonEmpty > 1 && titleRow(row, p.c1, p.c2) {
		return 0 // a title/note merged across the table
	}
	distinct := map[string]bool{}
	text := 0
	contrast := 0.0
	below := min(p.r2, r+25)
	for c := p.c1; c <= p.c2; c++ {
		h := cellAt(row, c)
		if h.IsEmpty() {
			continue
		}
		distinct[lower(strip(h.Text))] = true
		if h.Kind == KindString {
			text++
		}
		dominant, ok := dominantKind(m, r+1, below, c)
		if !ok {
			continue
		}
		switch {
		case h.Kind == KindString && dominant != KindString:
			contrast += 1.0
		case h.Kind == KindString:
			contrast += 0.35
		case isYear(h) && dominant == KindNumber && !mostlyYears(m, r+1, below, c):
			contrast += 1.0
		case h.Kind != dominant:
			contrast += 0.2
		default:
			contrast -= 0.6
		}
	}
	unique := -1.0
	if len(distinct) == nonEmpty {
		unique = 0.6
	}
	return float64(nonEmpty)/float64(width) + float64(text)/float64(nonEmpty) +
		2.0*contrast/float64(nonEmpty) + unique
}

// dominantKind is the most common kind among the non-empty cells (dates and date-times together); ties
// go to the first kind in declaration order.
func dominantKind(m [][]Cell, from, to, c int) (Kind, bool) {
	var counts [KindError + 1]int
	for r := from; r <= to; r++ {
		x := cellAt(m[r], c)
		if x.IsEmpty() {
			continue
		}
		counts[dateLike(x.Kind)]++
	}
	best, found := Kind(0), false
	for k, n := range counts {
		if n > 0 && (!found || n > counts[best]) {
			best, found = Kind(k), true
		}
	}
	return best, found
}
