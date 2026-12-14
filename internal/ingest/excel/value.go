package excel

import (
	"strconv"
	"unicode/utf8"

	"github.com/guregu/null/v6"
)

// valueKind is what a converted value holds.
type valueKind uint8

const (
	valueNull valueKind = iota
	valueText
	valueInt
	valueDecimal
	valueBool
)

// value is a cell converted to a column type (ColumnType.convert); the zero value is NULL.
type value struct {
	kind valueKind
	s    string  // valueText
	i    int64   // valueInt
	d    decimal // valueDecimal
	b    bool    // valueBool
}

func textValue(s string) value { return value{kind: valueText, s: s} }

func boolValue(b bool) value { return value{kind: valueBool, b: b} }

func (v value) isNull() bool { return v.kind == valueNull }

// appendJSON appends the value as a JSON value: a string (decimals too), an integer, a boolean or null.
func (v value) appendJSON(b []byte) []byte {
	switch v.kind {
	case valueText:
		return appendJSONString(b, v.s)
	case valueInt:
		return strconv.AppendInt(b, v.i, 10)
	case valueDecimal:
		// A string: JSON readers (DuckDB's included) parse numbers as doubles, losing digits.
		return appendJSONString(b, v.d.String())
	case valueBool:
		return strconv.AppendBool(b, v.b)
	case valueNull:
	}
	return append(b, "null"...)
}

// text is the value as preview text; NULL stays null.
func (v value) text() null.String {
	switch v.kind {
	case valueText:
		return null.StringFrom(v.s)
	case valueInt:
		return null.StringFrom(strconv.FormatInt(v.i, 10))
	case valueDecimal:
		return null.StringFrom(v.d.String())
	case valueBool:
		return null.StringFrom(strconv.FormatBool(v.b))
	case valueNull:
	}
	return null.String{}
}

// appendJSONString quotes s as a JSON string, escaping only what JSON requires.
func appendJSONString(b []byte, s string) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	for i := 0; i < len(s); {
		c := s[i]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				b = append(b, `�`...)
			} else {
				b = append(b, s[i:i+size]...)
			}
			i += size
			continue
		}
		switch c {
		case '"':
			b = append(b, '\\', '"')
		case '\\':
			b = append(b, '\\', '\\')
		case '\n':
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		case '\t':
			b = append(b, '\\', 't')
		case '\b':
			b = append(b, '\\', 'b')
		case '\f':
			b = append(b, '\\', 'f')
		default:
			if c < 0x20 {
				b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xF])
			} else {
				b = append(b, c)
			}
		}
		i++
	}
	return append(b, '"')
}
