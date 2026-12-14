package excel

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
)

// Range is a rectangular region in A1 terms: 1-based rows, 0-based columns. LastRow 0 means "to the end
// of the sheet".
type Range struct {
	FirstRow, LastRow, FirstCol, LastCol int
}

// Width is the number of columns.
func (r Range) Width() int { return r.LastCol - r.FirstCol + 1 }

func (r Range) openEnded() bool { return r.LastRow == 0 }

// String is the A1 form, e.g. "B4:E200" or "B4:E" when open-ended.
func (r Range) String() string {
	s := ColumnLetters(r.FirstCol) + strconv.Itoa(r.FirstRow) + ":" + ColumnLetters(r.LastCol)
	if !r.openEnded() {
		s += strconv.Itoa(r.LastRow)
	}
	return s
}

// Range is the first area.
func (c Candidate) Range() Range { return c.Areas[0] }

// Label is the candidate's areas in A1 form, e.g. "A2:C5, A9:C13".
func (c Candidate) Label() string { return formatRanges(c.Areas) }

// ColumnLetters is the A1 letters of a 0-based column index (0 → A, 26 → AA).
func ColumnLetters(index int) string {
	var b []byte
	for n := index + 1; n > 0; n = (n - 1) / 26 {
		b = append(b, byte('A'+(n-1)%26))
	}
	slices.Reverse(b)
	return string(b)
}

func columnIndex(letters string) int {
	n := 0
	for _, ch := range strings.ToUpper(letters) {
		n = n*26 + int(ch-'A'+1)
	}
	return n - 1
}

const ws = `[ \t\n\v\f\r]*`

var rangePattern = regexp.MustCompile(`^` + ws + `\$?([A-Za-z]{1,3})\$?([0-9]+)` + ws +
	`(?::` + ws + `\$?([A-Za-z]{1,3})\$?([0-9]+)?` + ws + `)?$`)

// parseRange parses "B4:E200", "B4:E" (open-ended) or "B4" (single cell).
func parseRange(text string) (Range, error) {
	m := rangePattern.FindStringSubmatch(text)
	notRange := apperr.Invalid("Not a cell range: '%s'. Use e.g. B4:E200 or B4:E.", text)
	if m == nil {
		return Range{}, notRange
	}
	c1 := columnIndex(m[1])
	r1, ok := atoi32(m[2])
	if !ok {
		return Range{}, notRange
	}
	c2, r2 := c1, r1
	if m[3] != "" {
		c2 = columnIndex(m[3])
		r2 = 0
		if m[4] != "" {
			if r2, ok = atoi32(m[4]); !ok {
				return Range{}, notRange
			}
			if r2 < r1 {
				return Range{}, apperr.Invalid("Range '%s' must go from top-left to bottom-right.", text)
			}
		}
	}
	if c2 < c1 || r1 < 1 {
		return Range{}, apperr.Invalid("Range '%s' must go from top-left to bottom-right.", text)
	}
	return Range{FirstRow: r1, LastRow: r2, FirstCol: c1, LastCol: c2}, nil
}

func atoi32(s string) (int, bool) {
	v, err := strconv.ParseInt(s, 10, 32)
	return int(v), err == nil
}

// maxAreas caps the ranges of one table.
const maxAreas = 50

var listSeparator = regexp.MustCompile(`[,;]`)

// parseRanges parses a comma/semicolon separated list of ranges, e.g. "B4:F20, B30:F55".
func parseRanges(text string) ([]Range, error) {
	if isBlank(text) {
		return nil, nil
	}
	var out []Range
	for _, part := range listSeparator.Split(text, -1) {
		if isBlank(part) {
			continue
		}
		r, err := parseRange(part)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
		if len(out) > maxAreas {
			return nil, apperr.Invalid("At most %d ranges.", maxAreas)
		}
	}
	return out, nil
}

func formatRanges(rs []Range) string {
	parts := make([]string, len(rs))
	for i, r := range rs {
		parts[i] = r.String()
	}
	return strings.Join(parts, ", ")
}

// rowSet is a set of sheet row numbers such as "10-12, 25, 40-" (open-ended), as sorted [from, to] spans.
type rowSet struct {
	spans [][2]int
}

var (
	rowListSeparator = regexp.MustCompile(`[,; \t\n\v\f\r]+`)
	rowSpanPattern   = regexp.MustCompile(`^([0-9]+)(?:` + ws + `-` + ws + `([0-9]*))?$`)
)

func parseRowSet(text string) (rowSet, error) {
	if isBlank(text) {
		return rowSet{}, nil
	}
	var spans [][2]int
	for _, part := range rowListSeparator.Split(text, -1) {
		if isBlank(part) {
			continue
		}
		m := rowSpanPattern.FindStringSubmatch(strip(part))
		notList := apperr.Invalid("Not a row list: '%s'. Use e.g. 10-12, 25", part)
		if m == nil {
			return rowSet{}, notList
		}
		from, ok := atoi32(m[1])
		if !ok {
			return rowSet{}, notList
		}
		to := from
		if strings.Contains(m[0], "-") {
			to = math.MaxInt32
			if m[2] != "" {
				if to, ok = atoi32(m[2]); !ok {
					return rowSet{}, notList
				}
			}
		}
		if from < 1 || to < from {
			return rowSet{}, apperr.Invalid("Bad row range '%s'", part)
		}
		spans = append(spans, [2]int{from, to})
		if len(spans) > 1000 {
			return rowSet{}, apperr.Invalid("Too many row ranges")
		}
	}
	slices.SortStableFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	return rowSet{spans: spans}, nil
}

func (s rowSet) contains(row int) bool {
	for _, sp := range s.spans {
		if row < sp[0] {
			return false
		}
		if row <= sp[1] {
			return true
		}
	}
	return false
}

// refColumn is the 0-based column of a cell reference such as "B4" (large values saturate).
func refColumn(ref string) (int, bool) {
	n, i := 0, 0
	for ; i < len(ref); i++ {
		c := ref[i] | 0x20
		if c < 'a' || c > 'z' {
			break
		}
		if n < 1<<24 {
			n = n*26 + int(c-'a'+1)
		}
	}
	return n - 1, i > 0
}

// refRow is the 0-based row of a cell reference (large values saturate).
func refRow(ref string) (int, bool) {
	i := 0
	for i < len(ref) && (ref[i]|0x20) >= 'a' && (ref[i]|0x20) <= 'z' {
		i++
	}
	if i == len(ref) {
		return 0, false
	}
	n := 0
	for ; i < len(ref); i++ {
		if ref[i] < '0' || ref[i] > '9' {
			return 0, false
		}
		if n < 1<<40 {
			n = n*10 + int(ref[i]-'0')
		}
	}
	return n - 1, true
}

// parseMerge parses "A1:C3" (or a single cell) into 0-based coordinates.
func parseMerge(ref string) (Merge, bool) {
	a, b, found := strings.Cut(strings.ReplaceAll(ref, "$", ""), ":")
	if !found {
		b = a
	}
	c1, ok1 := refColumn(a)
	r1, ok2 := refRow(a)
	c2, ok3 := refColumn(b)
	r2, ok4 := refRow(b)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return Merge{}, false
	}
	return Merge{FirstRow: r1, LastRow: r2, FirstCol: c1, LastCol: c2}, true
}
