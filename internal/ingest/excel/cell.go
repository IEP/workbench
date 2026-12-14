package excel

import (
	"fmt"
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

func isoDate(t time.Time) string {
	return fmt.Sprintf("%04d-%02d-%02d", t.Year(), int(t.Month()), t.Day())
}

// isoTime is HH:mm, with :ss only when the seconds aren't zero, and the fraction only when present.
func isoTime(t time.Time) string {
	s := fmt.Sprintf("%02d:%02d", t.Hour(), t.Minute())
	ns := t.Nanosecond()
	if t.Second() > 0 || ns > 0 {
		s += fmt.Sprintf(":%02d", t.Second())
		switch {
		case ns == 0:
		case ns%1_000_000 == 0:
			s += fmt.Sprintf(".%03d", ns/1_000_000)
		case ns%1000 == 0:
			s += fmt.Sprintf(".%06d", ns/1000)
		default:
			s += fmt.Sprintf(".%09d", ns)
		}
	}
	return s
}

func isoDateTime(t time.Time) string { return isoDate(t) + " " + isoTime(t) }
