package excel

import (
	"slices"
	"strconv"
	"strings"
)

// Missing-value markers used by statistics offices and spreadsheets (ONS [c]/[x], Eurostat ":", "..",
// "-", "n/a"…). They don't decide a column's type; under a non-text type they import as NULL.
var markers = func() map[string]bool {
	m := map[string]bool{}
	for _, s := range []string{
		"[c]", "[x]", "[z]", "[u]", "[w]", "[d]", "[e]", "[k]", "[b]", "[p]", "[r]", "[low]", ".",
		"..", "...", "-", "--", "–", "—", ":", "n/a", "na", "n.a.", "#n/a", "null", "nil", "*",
		"**", "x", "?",
	} {
		m[s] = true
	}
	return m
}()

func isMarker(c Cell) bool {
	return c.Kind == KindString && markers[lower(strip(c.Text))]
}

// profile is statistics over every cell of one column, used to pick its type and to explain the choice.
type profile struct {
	kinds       [KindError + 1]int
	markers     counter
	cells       int
	empty       int
	notIntegral bool
	examples    []string
}

func (p *profile) add(c Cell) {
	p.cells++
	if c.IsEmpty() {
		p.empty++
		return
	}
	if isMarker(c) {
		p.markers.add(strip(c.Text), 1)
		return
	}
	p.kinds[c.Kind]++
	if c.Kind == KindNumber {
		if _, ok := c.number().int64Exact(); !ok {
			p.notIntegral = true
		}
	}
	if len(p.examples) < 3 && !slices.Contains(p.examples, c.Text) {
		p.examples = append(p.examples, c.Text)
	}
}

func (p *profile) nonEmpty() int { return p.cells - p.empty }

func (p *profile) errors() int { return p.kinds[KindError] }

// nulls in the imported column: empty cells plus Excel errors such as #N/A.
func (p *profile) nulls() int { return p.empty + p.errors() }

// inferred is the narrowest type every non-empty cell fits. Anything mixed falls back to String, which
// never loses data; the user can still pick a stricter type (non-fitting cells then become NULL).
func (p *profile) inferred() ColumnType {
	var present []Kind
	for k, n := range p.kinds {
		if n > 0 && Kind(k) != KindError {
			present = append(present, Kind(k))
		}
	}
	switch len(present) {
	case 0:
		return TypeString // empty, or only markers
	case 1:
		switch present[0] {
		case KindNumber:
			if p.notIntegral {
				return TypeFloat64
			}
			return TypeInt64
		case KindBool:
			return TypeBool
		case KindDate:
			return TypeDate
		case KindDateTime:
			return TypeDateTime
		}
		return TypeString // string, time
	case 2:
		if present[0] == KindDate && present[1] == KindDateTime {
			return TypeDateTime
		}
	}
	return TypeString
}

// summary lists the kinds of the non-empty cells, most common first, for explaining a String fallback
// ("3 number, 1 string").
func (p *profile) summary() string {
	if p.nonEmpty() == 0 {
		return "empty"
	}
	var order []Kind
	for k, n := range p.kinds {
		if n > 0 {
			order = append(order, Kind(k))
		}
	}
	slices.SortStableFunc(order, func(a, b Kind) int { return p.kinds[b] - p.kinds[a] })
	var parts []string
	for _, k := range order {
		parts = append(parts, strconv.Itoa(p.kinds[k])+" "+k.String())
	}
	m := 0
	for _, k := range p.markers.keys {
		m += p.markers.get(k)
	}
	if m > 0 {
		s := strconv.Itoa(m) + " missing-value marker"
		if m > 1 {
			s += "s"
		}
		s += " (" + strings.Join(p.markers.keys, " ") + ")"
		if p.inferred() != TypeString {
			s += " → NULL"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}
