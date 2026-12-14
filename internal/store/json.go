package store

import "encoding/json"

// JSON columns. A value the server wrote always encodes; a row edited by hand that no longer decodes
// reads as empty rather than failing every request that touches it.

func encodeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

func decodeObject(s string) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(s), &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func decodeStrings(s string) []string {
	var out []string
	_ = json.Unmarshal([]byte(s), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func decodeStringMap(s string) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal([]byte(s), &m)
	if m == nil {
		m = map[string]string{}
	}
	return m
}

func encodeObject(m map[string]any) string {
	if m == nil {
		return "{}"
	}
	return encodeJSON(m)
}

func encodeStringMap(m map[string]string) string {
	if m == nil {
		return "{}"
	}
	return encodeJSON(m)
}

func encodeStrings(s []string) string {
	if s == nil {
		return "[]"
	}
	return encodeJSON(s)
}
