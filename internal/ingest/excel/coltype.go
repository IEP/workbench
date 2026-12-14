package excel

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/IEP/workbench/internal/apperr"
)

// ColumnType is the DuckDB type an Excel column becomes; its value is the DuckDB type name. A
// cell that doesn't fit the chosen type converts to NULL (and is counted), so a user's explicit type
// choice never fails an import. "" means "inferred" in a ColumnChoice.
type ColumnType string

// The column types an import offers, as DuckDB type names.
const (
	TypeString   ColumnType = "VARCHAR"
	TypeInt64    ColumnType = "BIGINT"
	TypeFloat64  ColumnType = "DOUBLE"
	TypeDecimal  ColumnType = "DECIMAL(38,10)"
	TypeBool     ColumnType = "BOOLEAN"
	TypeDate     ColumnType = "DATE"
	TypeDateTime ColumnType = "TIMESTAMP"
)

// typeNames are the short names ParseColumnType accepts besides the DuckDB names. Read only.
var typeNames = map[ColumnType]string{
	TypeString: "STRING", TypeInt64: "INT64", TypeFloat64: "FLOAT64", TypeDecimal: "DECIMAL",
	TypeBool: "BOOL", TypeDate: "DATE", TypeDateTime: "DATETIME",
}

// SQL is the column's DuckDB type.
func (t ColumnType) SQL() string { return string(t) }

// ParseColumnType accepts a short name (string, int64, float64, decimal, bool, date, datetime) or a
// DuckDB type name, case-insensitively and ignoring surrounding whitespace (no-break spaces
// included: no type name has any). Blank gives "" (inferred).
func ParseColumnType(s string) (ColumnType, error) {
	s = strings.TrimFunc(s, func(r rune) bool { return isSpace(r) || unicode.IsSpace(r) })
	if s == "" {
		return "", nil
	}
	upper := strings.ToUpper(s)
	for _, t := range ColumnTypes() {
		if upper == typeNames[t] || strings.EqualFold(string(t), strings.ReplaceAll(s, " ", "")) {
			return t, nil
		}
	}
	return "", apperr.Invalid("Unknown column type '%s'", s)
}

func (t ColumnType) valid() bool { _, ok := typeNames[t]; return ok }

// convert is the cell's value under this type, NULL when it doesn't fit.
func (t ColumnType) convert(c Cell) value {
	if c.IsEmpty() || c.Kind == KindError {
		return value{}
	}
	switch t {
	case TypeString:
		return textValue(c.Text)
	case TypeInt64:
		if d, ok := cellDecimal(c); ok {
			if v, ok := d.int64Exact(); ok {
				return value{kind: valueInt, i: v}
			}
		}
	case TypeFloat64, TypeDecimal:
		if d, ok := cellDecimal(c); ok {
			return value{kind: valueDecimal, d: d}
		}
	case TypeBool:
		if c.Kind == KindBool {
			return boolValue(c.asBool())
		}
		switch lower(strip(c.Text)) {
		case "true", "yes", "y", "1":
			return boolValue(true)
		case "false", "no", "n", "0":
			return boolValue(false)
		}
	case TypeDate:
		switch c.Kind {
		case KindDate, KindDateTime:
			return textValue(isoDate(c.time()))
		case KindString:
			if s, ok := parseISODate(strip(c.Text)); ok {
				return textValue(s)
			}
		}
	case TypeDateTime:
		switch c.Kind {
		case KindDate, KindDateTime:
			return textValue(isoDateTime(c.time()))
		case KindString:
			if s, ok := parseISODateTime(c.Text); ok {
				return textValue(s)
			}
		}
	}
	return value{}
}

func cellDecimal(c Cell) (decimal, bool) {
	switch c.Kind {
	case KindNumber:
		return c.number(), true
	case KindString:
		return parseDecimal(strip(c.Text))
	}
	return decimal{}, false
}

var (
	isoDatePattern = regexp.MustCompile(`^([0-9]{4})-([0-9]{2})-([0-9]{2})$`)
	isoTimePattern = regexp.MustCompile(`^([0-9]{2}):([0-9]{2})(?::([0-9]{2})(?:\.([0-9]{0,9}))?)?$`)
)

// parseISODate validates yyyy-MM-dd strictly (no 2023-02-29) and returns it normalised.
func parseISODate(s string) (string, bool) {
	t, ok := isoDateValue(s)
	if !ok {
		return "", false
	}
	return isoDate(t), true
}

func isoDateValue(s string) (time.Time, bool) {
	m := isoDatePattern.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if mo < 1 || mo > 12 || t.Day() != d || int(t.Month()) != mo {
		return time.Time{}, false
	}
	return t, true
}

// parseISODateTime accepts "yyyy-MM-dd HH:mm[:ss[.fraction]]" (or with T), else a date alone at
// midnight.
func parseISODateTime(s string) (string, bool) {
	t := strings.ReplaceAll(strip(s), " ", "T")
	if datePart, timePart, ok := cutT(t); ok {
		if d, ok := isoDateValue(datePart); ok {
			if m := isoTimePattern.FindStringSubmatch(timePart); m != nil {
				h, _ := strconv.Atoi(m[1])
				mi, _ := strconv.Atoi(m[2])
				sec, _ := strconv.Atoi(m[3])
				ns := 0
				if m[4] != "" {
					ns, _ = strconv.Atoi((m[4] + "000000000")[:9])
				}
				if h <= 23 && mi <= 59 && sec <= 59 {
					return isoDateTime(d.Add(time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute +
						time.Duration(sec)*time.Second + time.Duration(ns))), true
				}
			}
		}
	}
	if d, ok := parseISODate(strip(s)); ok {
		return d + " 00:00:00", true
	}
	return "", false
}

func cutT(s string) (string, string, bool) {
	if i := strings.IndexAny(s, "Tt"); i >= 0 {
		return s[:i], s[i+1:], true
	}
	return "", "", false
}
