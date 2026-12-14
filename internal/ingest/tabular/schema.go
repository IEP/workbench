package tabular

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
)

// A schema declares the types of some of a source's columns, by name. It is written the way people
// already have it, not only in DuckDB's terms:
//
//	id int, name string, signed_up date, notes        (a list; "name: type" works too)
//	CREATE TABLE t (id INTEGER NOT NULL, price NUMERIC(10,2), PRIMARY KEY (id))
//	{"id": "integer", "price": "number"}             (column → type)
//	[{"name": "id", "type": "INT64"}]                (BigQuery, Frictionless: also {"fields": [...]})
//	{"properties": {"id": {"type": "integer"}}}      (JSON Schema; format date / date-time)
//
// Type names come from SQL dialects, BigQuery, Spark, pandas, Polars and JSON Schema, and resolve to
// the types an import offers (TypeChoices, DECIMAL with its precision). A column without a type, typed
// AUTO, or not listed at all keeps the detected type. A value that doesn't fit a declared type fails the
// import.

// Field is one declared column; Type is "" for AUTO (detected).
type Field struct {
	Name string
	Type string
}

// Schema is a parsed schema, in the order written.
type Schema []Field

// ParseSchema reads a schema in any of the forms above; blank is no schema.
func ParseSchema(s string) (Schema, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	var fields Schema
	var err error
	if s[0] == '{' || s[0] == '[' {
		fields, err = parseJSONSchema(s)
	} else {
		fields, err = parseListSchema(s)
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, f := range fields {
		lower := strings.ToLower(f.Name)
		if seen[lower] {
			return nil, apperr.Invalid("Column '%s' appears twice in the schema", f.Name)
		}
		seen[lower] = true
	}
	return fields, nil
}

// Apply gives cols (a source's columns as detected) the declared types; a declared column must be one
// of them (matched exactly, else ignoring case). The result's Detected keeps what the reader produces.
// Columns declared AUTO get the detected type back and aren't Declared; Detected is left empty when it
// is the type.
func (s Schema) Apply(cols []Column) ([]Column, error) {
	out := make([]Column, len(cols))
	for i, c := range cols {
		out[i] = Column{Name: c.Name, Type: c.Type, Detected: c.detected(), Declared: c.Declared}
	}
	for _, f := range s {
		i := indexOfColumn(out, f.Name)
		if i < 0 {
			return nil, apperr.Invalid("Column '%s' in the schema isn't in the source (its columns: %s)", f.Name, columnList(cols))
		}
		if f.Type == "" {
			out[i].Type, out[i].Declared = out[i].Detected, false // AUTO: detected, even under detection none
		} else {
			out[i].Type, out[i].Declared = f.Type, true
		}
	}
	for i := range out {
		if out[i].Detected == out[i].Type {
			out[i].Detected = ""
		}
	}
	return out, nil
}

func indexOfColumn(cols []Column, name string) int {
	for i, c := range cols {
		if c.Name == name {
			return i
		}
	}
	for i, c := range cols {
		if strings.EqualFold(c.Name, name) {
			return i
		}
	}
	return -1
}

func columnList(cols []Column) string {
	names := make([]string, 0, min(len(cols), 12))
	for _, c := range cols[:min(len(cols), 12)] {
		names = append(names, c.Name)
	}
	if len(cols) > 12 {
		names = append(names, "…")
	}
	return strings.Join(names, ", ")
}

var createTable = regexp.MustCompile(`(?is)^\s*create\s+(?:or\s+replace\s+)?(?:temp(?:orary)?\s+)?table\s+[^(]*\((.*)\)[^)]*$`)

// tableConstraint starts a CREATE TABLE entry that isn't a column.
var tableConstraint = regexp.MustCompile(`(?i)^(constraint|primary\s+key|foreign\s+key|unique|check|index|key)\b`)

// parseListSchema reads "name type" entries separated by commas or new lines, or a CREATE TABLE.
func parseListSchema(s string) (Schema, error) {
	if m := createTable.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	var out Schema
	for _, entry := range splitEntries(s) {
		entry = strings.TrimSpace(entry)
		if entry == "" || strings.HasPrefix(entry, "--") || strings.HasPrefix(entry, "#") || tableConstraint.MatchString(entry) {
			continue
		}
		name, rest, err := splitName(entry)
		if err != nil {
			return nil, err
		}
		typ, err := resolveLeadingType(rest, name)
		if err != nil {
			return nil, err
		}
		out = append(out, Field{Name: name, Type: typ})
	}
	if len(out) == 0 {
		return nil, apperr.Invalid("The schema lists no columns")
	}
	return out, nil
}

// splitEntries splits at commas, semicolons and new lines outside quotes and parentheses.
func splitEntries(s string) []string {
	var out []string
	var cur strings.Builder
	depth, quote := 0, rune(0)
	for _, c := range s {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '`' || c == '\'':
			quote = c
		case c == '[' && strings.TrimSpace(cur.String()) == "":
			quote = ']' // a [bracketed] name
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && (c == ',' || c == ';' || c == '\n'):
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(c)
	}
	return append(out, cur.String())
}

// splitName takes the column name off an entry: quoted ("…", `…`, […]) or up to a colon or space.
func splitName(entry string) (string, string, error) {
	if closer, ok := map[byte]byte{'"': '"', '`': '`', '[': ']', '\'': '\''}[entry[0]]; ok {
		// The closing quote; a doubled one is part of the name.
		end := -1
		for i := 1; i < len(entry); i++ {
			if entry[i] != closer {
				continue
			}
			if closer != ']' && i+1 < len(entry) && entry[i+1] == closer {
				i++
				continue
			}
			end = i
			break
		}
		if end < 0 {
			return "", "", apperr.Invalid("Unclosed quote in the schema: %s", entry)
		}
		name := entry[1:end]
		if closer != ']' {
			name = strings.ReplaceAll(name, string(closer)+string(closer), string(closer))
		}
		rest := strings.TrimSpace(entry[end+1:])
		return requireName(name, strings.TrimSpace(strings.TrimPrefix(rest, ":")))
	}
	if i := strings.IndexByte(entry, ':'); i >= 0 {
		return requireName(strings.TrimSpace(entry[:i]), strings.TrimSpace(entry[i+1:]))
	}
	name, rest, _ := strings.Cut(entry, " ")
	if j := strings.IndexByte(name, '\t'); j >= 0 {
		name, rest = name[:j], name[j+1:]+" "+rest
	}
	return requireName(name, strings.TrimSpace(rest))
}

func requireName(name, rest string) (string, string, error) {
	if strings.TrimSpace(name) == "" {
		return "", "", apperr.Invalid("A schema entry has no column name")
	}
	return name, rest, nil
}

// resolveLeadingType finds the type at the start of a column definition: the longest run of words that
// names one, so constraints after it (NOT NULL, PRIMARY KEY, DEFAULT …) are ignored. Nothing is AUTO.
func resolveLeadingType(def, column string) (string, error) {
	words := typeWords(def)
	if len(words) == 0 {
		return "", nil
	}
	for n := min(len(words), 4); n > 0; n-- {
		if t, ok := resolveType(strings.Join(words[:n], " ")); ok {
			return t, nil
		}
	}
	return "", unknownType(words[0], column)
}

// typeWords splits a definition into words, keeping a parenthesized part with the word before it.
func typeWords(def string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, c := range def {
		switch {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && (c == ' ' || c == '\t'):
			flush()
			continue
		}
		cur.WriteRune(c)
	}
	flush()
	// "NUMERIC (10, 2)": a parenthesized word belongs to the one before it.
	for i := 1; i < len(out); i++ {
		if strings.HasPrefix(out[i], "(") {
			out[i-1] += out[i]
			out = append(out[:i], out[i+1:]...)
			i--
		}
	}
	return out
}

func unknownType(typ, column string) error {
	return apperr.Invalid("Unknown type '%s' for column '%s': use string, integer, number, decimal, boolean, date, timestamp or auto", typ, column)
}

// parseJSONSchema reads the JSON forms: column → type, a list of fields, {"fields": [...]}, or JSON Schema.
func parseJSONSchema(s string) (Schema, error) {
	var v any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, apperr.Invalid("The schema isn't valid JSON: %v", err)
	}
	var out Schema
	add := func(name string, t any) error {
		typ, err := jsonFieldType(t, name)
		if err != nil {
			return err
		}
		out = append(out, Field{Name: name, Type: typ})
		return nil
	}
	switch v := v.(type) {
	case []any:
		if err := addFields(v, add); err != nil {
			return nil, err
		}
	case map[string]any:
		switch {
		case isObject(v["properties"]):
			// JSON Schema: keys in the order written, which a map loses.
			props := v["properties"].(map[string]any)
			for _, name := range orderedKeys(s, "properties", props) {
				if err := add(name, props[name]); err != nil {
					return nil, err
				}
			}
		case isArray(v["fields"]):
			if err := addFields(v["fields"].([]any), add); err != nil {
				return nil, err
			}
		default:
			for _, name := range orderedKeys(s, "", v) {
				if err := add(name, v[name]); err != nil {
					return nil, err
				}
			}
		}
	default:
		return nil, apperr.Invalid("A JSON schema is an object or a list of fields")
	}
	if len(out) == 0 {
		return nil, apperr.Invalid("The schema lists no columns")
	}
	return out, nil
}

func addFields(list []any, add func(string, any) error) error {
	for _, item := range list {
		f, ok := item.(map[string]any)
		name, _ := f["name"].(string)
		if !ok || strings.TrimSpace(name) == "" {
			return apperr.Invalid(`Each field of a JSON schema needs a "name"`)
		}
		t := f["type"]
		if f["format"] != nil {
			t = f // JSON Schema style field: type and format
		}
		if err := add(name, t); err != nil {
			return err
		}
	}
	return nil
}

// jsonFieldType resolves a JSON schema's type: a name, null (AUTO), or a JSON Schema object with type
// (a name or a list with "null") and format.
func jsonFieldType(t any, column string) (string, error) {
	switch t := t.(type) {
	case nil:
		return "", nil
	case string:
		if typ, ok := resolveType(t); ok {
			return typ, nil
		}
		return "", unknownType(t, column)
	case map[string]any:
		if format, _ := t["format"].(string); format != "" {
			if typ, ok := resolveType(format); ok {
				return typ, nil
			}
		}
		switch tt := t["type"].(type) {
		case nil:
			return "", nil
		case []any:
			for _, x := range tt {
				if name, _ := x.(string); name != "" && name != "null" {
					return jsonFieldType(name, column)
				}
			}
			return "", nil
		default:
			return jsonFieldType(tt, column)
		}
	}
	return "", apperr.Invalid("The type of column '%s' must be a name", column)
}

func isObject(v any) bool { _, ok := v.(map[string]any); return ok }
func isArray(v any) bool  { _, ok := v.([]any); return ok }

// orderedKeys is m's keys in the order they appear in the JSON text s, under the top-level key parent
// ("" for the top-level object itself).
func orderedKeys(s, parent string, m map[string]any) []string {
	dec := json.NewDecoder(strings.NewReader(s))
	if _, err := dec.Token(); err != nil { // {
		return sortedKeys(m)
	}
	if parent != "" {
		for dec.More() {
			tok, err := dec.Token()
			if err != nil {
				return sortedKeys(m)
			}
			if k, _ := tok.(string); k == parent {
				if _, err := dec.Token(); err != nil { // {
					return sortedKeys(m)
				}
				break
			}
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return sortedKeys(m)
			}
		}
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return sortedKeys(m)
		}
		k, _ := tok.(string)
		keys = append(keys, k)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return sortedKeys(m)
		}
	}
	if len(keys) != len(m) {
		return sortedKeys(m)
	}
	return keys
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// typeAliases map normalized type names (lower case, single spaces, no size) to an import type; "" is
// AUTO. Names from SQL dialects, BigQuery, Spark, pandas, Polars, Frictionless and JSON Schema.
var typeAliases = func() map[string]string {
	m := map[string]string{}
	add := func(typ string, names ...string) {
		for _, n := range names {
			m[n] = typ
		}
	}
	add("", "auto", "infer", "detect", "detected", "any", "?", "*")
	add("VARCHAR", "varchar", "string", "str", "text", "char", "character", "character varying", "nvarchar", "nchar",
		"ntext", "bpchar", "clob", "tinytext", "mediumtext", "longtext", "utf8", "large_string", "object", "category",
		"uuid", "json", "jsonb", "array", "list", "struct", "record", "enum", "set", "xml", "citext", "geojson")
	add("BIGINT", "bigint", "int", "integer", "int2", "int4", "int8", "int16", "int32", "int64", "int128", "smallint",
		"tinyint", "mediumint", "long", "short", "byte", "hugeint", "uint8", "uint16", "uint32", "uint64", "ubigint",
		"uinteger", "usmallint", "utinyint", "serial", "bigserial", "smallserial", "signed", "unsigned", "year",
		"bigint unsigned", "int unsigned", "integer unsigned", "longtype", "integertype", "shorttype", "bytetype")
	add("DOUBLE", "double", "double precision", "float", "float2", "float4", "float8", "float16", "float32", "float64",
		"real", "number", "binary_double", "binary_float", "doubletype", "floattype")
	add("DECIMAL(38,10)", "decimal", "numeric", "dec", "money", "smallmoney", "bignumeric", "bigdecimal", "number(*)",
		"decimaltype")
	add("BOOLEAN", "boolean", "bool", "bit", "logical", "booleantype")
	add("DATE", "date", "datetype", "date32", "date64")
	add("TIMESTAMP", "timestamp", "datetime", "datetime2", "smalldatetime", "date-time", "timestamp without time zone",
		"timestamp with time zone", "timestamptz", "timestamp_ntz", "timestamp_ltz", "timestamp_tz", "datetimeoffset",
		"timestamptype", "timestampntztype", "datetime64", "instant")
	return m
}()

var (
	sizeSuffix = regexp.MustCompile(`\s*\(([^)]*)\)\s*$`)
	// pandas datetime64[ns]; not a list's [].
	bracketSuffix = regexp.MustCompile(`\[[^\]]+\]$`)
)

// resolveType turns a type name from any of the vocabularies into an import type ("" is AUTO). DECIMAL
// and NUMERIC keep a precision and scale DuckDB accepts.
func resolveType(name string) (string, bool) {
	n := strings.ToLower(strings.Join(strings.Fields(name), " "))
	n = strings.TrimSuffix(n, "?")                     // Kotlin / C#: Int?
	n = strings.TrimSuffix(n, " nullable")             // Arrow-ish
	n = bracketSuffix.ReplaceAllString(n, "")          // pandas datetime64[ns], tz-aware [ns, UTC]
	n = strings.TrimPrefix(n, "nullable(")             // ClickHouse Nullable(Int64)
	n = strings.TrimSuffix(n, ")")                     // its closing parenthesis, or a size's (put back below)
	n = strings.TrimSuffix(n, " not null")             // stray constraint
	if strings.Count(n, "(") > strings.Count(n, ")") { // a size whose ")" was trimmed above
		n += ")"
	}
	var args string
	if m := sizeSuffix.FindStringSubmatch(n); m != nil {
		args, n = strings.ReplaceAll(m[1], " ", ""), strings.TrimSpace(n[:len(n)-len(m[0])])
	}
	if n == "number" && args != "" { // Oracle NUMBER(10,2)
		n = "numeric"
	}
	typ, ok := typeAliases[n]
	if !ok && strings.HasSuffix(n, "type") { // Spark: StringType, DecimalType(10,2)
		typ, ok = typeAliases[strings.TrimSuffix(n, "type")]
	}
	if !ok {
		return "", false
	}
	if strings.HasPrefix(typ, "DECIMAL") && args != "" {
		return decimalType(args)
	}
	return typ, true
}

// decimalType is DECIMAL(p,s) for "p" or "p,s" within DuckDB's limits (precision 1–38).
func decimalType(args string) (string, bool) {
	ps := strings.Split(args, ",")
	if len(ps) > 2 || ps[0] == "*" {
		return "DECIMAL(38,10)", ps[0] == "*"
	}
	p, err := strconv.Atoi(ps[0])
	if err != nil || p < 1 || p > 38 {
		return "", false
	}
	sc := 0
	if len(ps) == 2 {
		if sc, err = strconv.Atoi(ps[1]); err != nil || sc < 0 || sc > p {
			return "", false
		}
	}
	return "DECIMAL(" + strconv.Itoa(p) + "," + strconv.Itoa(sc) + ")", true
}

var decimalPattern = regexp.MustCompile(`^DECIMAL\(([0-9]{1,2}),([0-9]{1,2})\)$`)

// importType is the canonical form of a type the user may choose: one of TypeChoices, or DECIMAL(p,s)
// within DuckDB's limits; false for anything else. Only these reach SQL.
func importType(t string) (string, bool) {
	norm := strings.ToUpper(strings.ReplaceAll(t, " ", ""))
	for _, c := range TypeChoices() {
		if norm == strings.ReplaceAll(c, " ", "") {
			return c, true
		}
	}
	if m := decimalPattern.FindStringSubmatch(norm); m != nil {
		return decimalType(m[1] + "," + m[2])
	}
	return "", false
}
