package excel

import "regexp"

// Row shapes layout detection tells apart: footers (totals, notes, sources), titles, notes, year rows
// and how filled a row is within a column span.

// footerPattern matches the first text of a total/subtotal/notes/source row.
var footerPattern = regexp.MustCompile(`(?i)^[ \t\n\v\f\r]*(grand[ \t\n\v\f\r]+total|sub-?[ \t\n\v\f\r]*total|totals?|sum|jumlah|total[ \t\n\v\f\r]+keseluruhan|notes?|source|sumber|keterangan|catatan|\*)[^\n\r\x{85}\x{2028}\x{2029}]*$`)

var footerWordSplit = regexp.MustCompile(`[ \t\n\v\f\r:]+`)

// footerWord is the leading word of a total/subtotal/notes-like row (e.g. "Subtotal"), or "".
func footerWord(row []Cell) string {
	t, ok := firstTextIn(row, 0, len(row)-1)
	if !ok || !footerPattern.MatchString(t) {
		return ""
	}
	return footerWordSplit.Split(t, -1)[0]
}

func isFooter(row []Cell, c1, c2 int) bool {
	t, ok := firstTextIn(row, c1, c2)
	return ok && footerPattern.MatchString(t)
}

// firstTextIn is the first non-empty cell's text when that cell is text.
func firstTextIn(row []Cell, c1, c2 int) (string, bool) {
	for c := c1; c <= c2; c++ {
		x := cellAt(row, c)
		if !x.IsEmpty() {
			if x.Kind == KindString {
				return strip(x.Text), true
			}
			return "", false
		}
	}
	return "", false
}

func cellAt(row []Cell, c int) Cell {
	if c < len(row) {
		return row[c]
	}
	return emptyCell
}

func blankRowIn(row []Cell, c1, c2 int) bool {
	for c := c1; c <= c2; c++ {
		if !cellAt(row, c).IsEmpty() {
			return false
		}
	}
	return true
}

func filledIn(row []Cell, c1, c2 int) int {
	n := 0
	for c := c1; c <= c2; c++ {
		if !cellAt(row, c).IsEmpty() {
			n++
		}
	}
	return n
}

func allText(row []Cell, c1, c2 int) bool {
	for c := c1; c <= c2; c++ {
		if x := cellAt(row, c); !x.IsEmpty() && x.Kind != KindString {
			return false
		}
	}
	return true
}

// singleValue: one distinct value across all non-empty cells of the row (a merged title or note).
func singleValue(row []Cell, c1, c2 int) bool {
	v, found := "", false
	for c := c1; c <= c2; c++ {
		x := cellAt(row, c)
		if x.IsEmpty() {
			continue
		}
		if !found {
			v, found = x.Text, true
		} else if v != x.Text {
			return false
		}
	}
	return found
}

// titleRow: one value repeated from the table's left edge (merged across). Group headers ("2023" over
// its quarters) also repeat one value but leave the label column on the left blank.
func titleRow(row []Cell, c1, c2 int) bool {
	return singleValue(row, c1, c2) && !cellAt(row, c1).IsEmpty()
}

// noteRow: one text value (alone, or merged across the row) in a table wider than one column.
func noteRow(row []Cell, c1, c2 int) bool {
	if c2 == c1 || !singleValue(row, c1, c2) {
		return false
	}
	for c := c1; c <= c2; c++ {
		if x := cellAt(row, c); !x.IsEmpty() {
			return x.Kind == KindString
		}
	}
	return false
}

func countBlank(m [][]Cell, from, c1, c2 int) int {
	n := 0
	for from+n < len(m) && blankRowIn(m[from+n], c1, c2) {
		n++
	}
	return n
}

func isYear(x Cell) bool {
	if x.Kind != KindNumber || !x.number().isWhole() {
		return false
	}
	v := x.number().int32Bits()
	return v >= 1900 && v <= 2100
}

func mostlyYears(m [][]Cell, from, to, c int) bool {
	years, numbers := 0, 0
	for r := from; r <= to; r++ {
		x := cellAt(m[r], c)
		if x.Kind != KindNumber {
			continue
		}
		numbers++
		if isYear(x) {
			years++
		}
	}
	return numbers > 0 && years*2 >= numbers
}

// titleOnly: every row holds one repeated value (a merged title, a note), so it isn't a table.
func titleOnly(m [][]Cell, r1, r2, c1, c2 int) bool {
	for r := r1; r <= r2; r++ {
		values := map[string]bool{}
		for c := c1; c <= c2; c++ {
			if x := cellAt(m[r], c); !x.IsEmpty() {
				values[x.Text] = true
			}
		}
		if len(values) > 1 {
			return false
		}
	}
	return true
}

func hasRepeats(row []Cell, c1, c2 int) bool {
	for c := c1 + 1; c <= c2; c++ {
		a, b := cellAt(row, c-1), cellAt(row, c)
		if !a.IsEmpty() && a.Text == b.Text {
			return true
		}
	}
	return false
}

func yearLikeRow(row []Cell, c1, c2 int) bool {
	seen := map[string]bool{}
	years, nonEmpty := 0, 0
	for c := c1; c <= c2; c++ {
		x := cellAt(row, c)
		if x.IsEmpty() {
			continue
		}
		nonEmpty++
		if seen[x.Text] {
			return false
		}
		seen[x.Text] = true
		if x.Kind == KindString {
			continue
		}
		if x.Kind != KindNumber || !x.number().isWhole() {
			return false
		}
		if v := x.number().int32Bits(); v < 1900 || v > 2100 {
			return false
		}
		years++
	}
	return nonEmpty > 0 && years > 0
}
