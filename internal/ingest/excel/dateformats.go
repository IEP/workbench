package excel

import (
	"regexp"
	"strings"
)

// temporal is what an Excel number format renders.
type temporal int

const (
	notTemporal temporal = iota
	dateOnly
	timeOnly
	dateTime
)

// Built-in date/time format ids (ECMA-376 §18.8.30) whose format string may be absent from the file.
func builtinTemporal(id int) temporal {
	switch id {
	case 18, 19, 20, 21, 45, 46, 47:
		return timeOnly
	case 22:
		return dateTime
	case 14, 15, 16, 17:
		return dateOnly
	}
	return notTemporal
}

var (
	quotedLiteral = regexp.MustCompile(`"[^"]*"`)
	escapedChar   = regexp.MustCompile(`\\.`)
)

// classifyFormat decides whether a number format renders a date and/or a time. hasID is false when the
// cell has no style.
func classifyFormat(id int, hasID bool, format string) temporal {
	if isBlank(format) {
		if !hasID {
			return notTemporal
		}
		return builtinTemporal(id)
	}
	// Only the first section (positive numbers) matters; drop quoted literals, escapes and [colour] /
	// [locale] tags but keep elapsed-time tags like [h] / [mm] / [ss].
	f, _, _ := strings.Cut(format, ";")
	f = quotedLiteral.ReplaceAllString(f, "")
	f = escapedChar.ReplaceAllString(f, "")
	f = dropBracketTags(f)
	f = strings.NewReplacer("[", "", "]", "").Replace(f)
	f = lower(f)
	if f == "general" || strings.Contains(f, "@") {
		return notTemporal
	}
	hasTime := strings.ContainsAny(f, "hs")
	hasDate := strings.ContainsAny(f, "dy") || (strings.Contains(f, "m") && !hasTime)
	switch {
	case hasDate && hasTime:
		return dateTime
	case hasDate:
		return dateOnly
	case hasTime:
		return timeOnly
	}
	return notTemporal
}

// dropBracketTags removes "[...]" tags except elapsed-time ones made only of h, m and s.
func dropBracketTags(f string) string {
	var b strings.Builder
	for i := 0; i < len(f); i++ {
		if f[i] == '[' && !elapsedTag(f[i+1:]) {
			if j := strings.IndexByte(f[i+1:], ']'); j >= 0 {
				i += j + 1
				continue
			}
		}
		b.WriteByte(f[i])
	}
	return b.String()
}

func elapsedTag(rest string) bool {
	n := 0
	for n < len(rest) && (rest[n] == 'h' || rest[n] == 'm' || rest[n] == 's') {
		n++
	}
	return n > 0 && n < len(rest) && rest[n] == ']'
}
