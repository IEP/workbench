package excel

import (
	"strings"
	"unicode"
	"unicode/utf16"
)

// isSpace is the whitespace test used for blank cells, trimming and matching. Unlike unicode.IsSpace
// it treats no-break spaces (U+00A0, U+2007, U+202F) as content: spreadsheets use them inside values.
func isSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', 0x1C, 0x1D, 0x1E, 0x1F:
		return true
	case 0x00A0, 0x2007, 0x202F:
		return false
	}
	return unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
}

func strip(s string) string { return strings.TrimFunc(s, isSpace) }

func isBlank(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !isSpace(r) }) < 0
}

func lower(s string) string { return strings.ToLower(s) }

// truncateUnits keeps the first n UTF-16 code units of s (the unit spreadsheets count lengths in),
// never splitting a character.
func truncateUnits(s string, n int) string {
	units := 0
	for i, r := range s {
		w := utf16.RuneLen(r)
		if w < 1 {
			w = 1
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

func unitLen(s string) int {
	n := 0
	for _, r := range s {
		if w := utf16.RuneLen(r); w > 1 {
			n += w
		} else {
			n++
		}
	}
	return n
}

// counter counts keys and remembers the order they were first seen in.
type counter struct {
	keys []string
	n    map[string]int
}

func (c *counter) add(key string, by int) {
	if c.n == nil {
		c.n = map[string]int{}
	}
	if _, ok := c.n[key]; !ok {
		c.keys = append(c.keys, key)
	}
	c.n[key] += by
}

func (c *counter) get(key string) int { return c.n[key] }

func (c *counter) counts() []ColumnCount {
	out := make([]ColumnCount, 0, len(c.keys))
	for _, k := range c.keys {
		out = append(out, ColumnCount{Column: k, N: c.n[k]})
	}
	return out
}
