package query

import "strings"

// finiteJSON is a row as DuckDB wrote it, with the non-finite floats it writes bare (NaN, Infinity,
// -Infinity, at any depth: in lists and structs too) turned into strings, so the row is valid JSON.
// Outside strings, JSON has no other bare words starting with N or I.
func finiteJSON(row string) string {
	if !strings.Contains(row, "NaN") && !strings.Contains(row, "Infinity") {
		return row
	}
	var sb strings.Builder
	sb.Grow(len(row) + 8)
	inString := false
	for i := 0; i < len(row); i++ {
		c := row[i]
		if inString {
			sb.WriteByte(c)
			switch c {
			case '\\':
				if i+1 < len(row) {
					i++
					sb.WriteByte(row[i])
				}
			case '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			sb.WriteByte(c)
			continue
		}
		matched := false
		for _, word := range [...]string{"NaN", "Infinity", "-Infinity"} {
			if strings.HasPrefix(row[i:], word) {
				sb.WriteString(`"` + word + `"`)
				i += len(word) - 1
				matched = true
				break
			}
		}
		if !matched {
			sb.WriteByte(c)
		}
	}
	return sb.String()
}
