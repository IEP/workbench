package excel

import (
	"strconv"
	"time"
)

// Kind is what a cell holds once interpreted. Excel stores dates as numbers, so a number with a date
// format is a date, date-time or time here.
type Kind uint8

// The kinds a cell can hold. The zero Kind is an empty cell.
const (
	KindEmpty Kind = iota
	KindString
	KindNumber
	KindBool
	KindDate
	KindDateTime
	KindTime
	// KindError is an Excel error value such as #N/A; it imports as NULL.
	KindError
)

// String is the kind's name in profile summaries ("3 number, 1 string").
func (k Kind) String() string {
	names := [...]string{"empty", "string", "number", "boolean", "date", "datetime", "time", "error"}
	if int(k) >= len(names) {
		return "Kind(" + strconv.Itoa(int(k)) + ")"
	}
	return names[k]
}

// Cell is one spreadsheet cell, already interpreted. Formula cells carry their cached result. Text is
// the cell as text (numbers without trailing zeros, dates as ISO text, errors as their code).
type Cell struct {
	Kind Kind
	Text string
	v    *cellValue // numbers and dates only, so the common cells stay small
}

type cellValue struct {
	num decimal
	t   time.Time // UTC, whole seconds
}

var emptyCell = Cell{}

// IsEmpty reports a cell with nothing in it, or only whitespace.
func (c Cell) IsEmpty() bool {
	return c.Kind == KindEmpty || (c.Kind == KindString && isBlank(c.Text))
}

func (c Cell) number() decimal { return c.v.num }

func (c Cell) time() time.Time { return c.v.t }

func stringCell(s string) Cell { return Cell{Kind: KindString, Text: s} }

func numberCell(n decimal) Cell {
	return Cell{Kind: KindNumber, Text: n.stripped().plain(), v: &cellValue{num: n}}
}

func boolCell(b bool) Cell {
	if b {
		return Cell{Kind: KindBool, Text: "true"}
	}
	return Cell{Kind: KindBool, Text: "false"}
}

func errorCell(code string) Cell { return Cell{Kind: KindError, Text: code} }

func temporalCell(k Kind, t time.Time) Cell {
	var text string
	switch k {
	case KindDate:
		text = isoDate(t)
	case KindTime:
		text = isoTime(t)
	default:
		text = isoDateTime(t)
	}
	return Cell{Kind: k, Text: text, v: &cellValue{t: t}}
}

func (c Cell) asBool() bool { return c.Text == "true" }

// The iso* texts are built in a stack buffer: they run for every date cell, and the only allocation
// left is the returned string.

func isoDate(t time.Time) string {
	var buf [10]byte
	return string(appendISODate(buf[:0], t))
}

func isoTime(t time.Time) string {
	var buf [18]byte
	return string(appendISOTime(buf[:0], t))
}

func isoDateTime(t time.Time) string {
	var buf [29]byte
	b := append(appendISODate(buf[:0], t), ' ')
	return string(appendISOTime(b, t))
}

// appendISODate appends YYYY-MM-DD; the year is never negative here.
func appendISODate(b []byte, t time.Time) []byte {
	y, m, d := t.Date()
	b = appendPadded(b, y, 4)
	b = appendPadded(append(b, '-'), int(m), 2)
	return appendPadded(append(b, '-'), d, 2)
}

// appendISOTime appends HH:mm, with :ss only when the seconds aren't zero, and the fraction only when
// present (as milli-, micro- or nanoseconds, whichever is exact).
func appendISOTime(b []byte, t time.Time) []byte {
	b = appendPadded(b, t.Hour(), 2)
	b = appendPadded(append(b, ':'), t.Minute(), 2)
	ns := t.Nanosecond()
	if t.Second() == 0 && ns == 0 {
		return b
	}
	b = appendPadded(append(b, ':'), t.Second(), 2)
	switch {
	case ns == 0:
	case ns%1_000_000 == 0:
		b = appendPadded(append(b, '.'), ns/1_000_000, 3)
	case ns%1000 == 0:
		b = appendPadded(append(b, '.'), ns/1000, 6)
	default:
		b = appendPadded(append(b, '.'), ns, 9)
	}
	return b
}

// appendPadded appends n (not negative) zero-padded to width digits, like %0*d.
func appendPadded(b []byte, n, width int) []byte {
	var digits [20]byte
	s := strconv.AppendInt(digits[:0], int64(n), 10)
	for range width - len(s) {
		b = append(b, '0')
	}
	return append(b, s...)
}
