package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// parseRow splits one result row (a JSON array, with 64-bit integers and decimals as strings) into raw
// values, so they keep their exact text.
func parseRow(row string) ([]json.RawMessage, error) {
	var vals []json.RawMessage
	if err := json.Unmarshal([]byte(row), &vals); err != nil {
		return nil, fmt.Errorf("bad row from server: %w", err)
	}
	return vals, nil
}

// cellText is a value as shown in a table: strings without quotes, null as NULL, anything else as
// compact JSON.
func cellText(v json.RawMessage) string {
	v = bytes.TrimSpace(v)
	switch {
	case len(v) == 0 || string(v) == "null":
		return "NULL"
	case v[0] == '"':
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			return s
		}
	}
	var b bytes.Buffer
	if err := json.Compact(&b, v); err != nil {
		return string(v)
	}
	return b.String()
}

// rowObject is a row as one JSON object, keyed by column name in column order.
func rowObject(cols []string, vals []json.RawMessage) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, c := range cols {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		var v json.RawMessage
		if i < len(vals) {
			v = vals[i]
		}
		if len(bytes.TrimSpace(v)) == 0 {
			b.WriteString("null")
			continue
		}
		if err := json.Compact(&b, v); err != nil {
			return nil, fmt.Errorf("bad value in column %s: %w", c, err)
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// truncate shortens s to at most n runes, marking the cut with an ellipsis.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:n-1]), " ") + "…"
}
