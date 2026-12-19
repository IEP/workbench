package query

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/duck"
)

// Query parameters are written {name:Type} in the SQL, with a DuckDB type ({region:VARCHAR},
// {since:DATE}, {n:INTEGER}). Before a query runs, each becomes CAST($name AS Type) and its value is
// bound as a named parameter, so values are never spliced into SQL text. Unused values are ignored, so
// a notebook's values go with every query of it.
//
// DuckDB writes structs the same way ({k: 1}), so only a known type name makes a placeholder: {k: 1}
// and {k: 'x'} stay structs. A struct whose value is a column named like a type ({k: date}) needs its
// key quoted ({'k': date}).

// placeholderRe matches {name:Type}.
var placeholderRe = regexp.MustCompile(`\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*:\s*([^{}]+?)\s*}`)

// typeRe is what a parameter's type may look like: a type name, optionally with numbers in
// parentheses (DECIMAL(18, 2)) and list brackets (INTEGER[]).
var typeRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_ ]*?)\s*(\(\s*\d+(\s*,\s*\d+)?\s*\))?(\[\])*$`)

// typeNames are the DuckDB type names (and aliases) a placeholder may have.
var typeNames = map[string]bool{
	"VARCHAR": true, "TEXT": true, "STRING": true, "CHAR": true, "BPCHAR": true,
	"BOOLEAN": true, "BOOL": true, "LOGICAL": true,
	"TINYINT": true, "INT1": true, "SMALLINT": true, "INT2": true, "SHORT": true,
	"INTEGER": true, "INT": true, "INT4": true, "SIGNED": true, "BIGINT": true, "INT8": true, "LONG": true,
	"HUGEINT": true, "INT128": true, "UTINYINT": true, "USMALLINT": true, "UINTEGER": true, "UBIGINT": true, "UHUGEINT": true,
	"FLOAT": true, "FLOAT4": true, "REAL": true, "DOUBLE": true, "FLOAT8": true,
	"DECIMAL": true, "NUMERIC": true,
	"DATE": true, "TIME": true, "TIMESTAMP": true, "DATETIME": true, "TIMESTAMPTZ": true,
	"TIMESTAMP WITH TIME ZONE": true, "INTERVAL": true, "UUID": true, "BLOB": true, "JSON": true,
}

// isType says whether a placeholder's type is a DuckDB type (so the braces are a placeholder, not a
// struct).
func isType(typ string) bool {
	m := typeRe.FindStringSubmatch(strings.TrimSpace(typ))
	return m != nil && typeNames[strings.ToUpper(strings.Join(strings.Fields(m[1]), " "))]
}

var paramName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

const (
	maxParams     = 50
	maxParamValue = 10_000
)

// Param is a placeholder: its name and DuckDB type.
type Param struct {
	Name string
	Type string
}

// Placeholders are the placeholders in sql, in order of first use (the first type wins).
func Placeholders(sql string) []Param {
	var out []Param
	seen := map[string]bool{}
	for _, m := range placeholderRe.FindAllStringSubmatch(sql, -1) {
		if !isType(m[2]) {
			continue // a struct literal
		}
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, Param{Name: m[1], Type: strings.TrimSpace(m[2])})
		}
	}
	return out
}

// Names are the placeholder names in sql, in order of first use.
func Names(sql string) []string {
	ps := Placeholders(sql)
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

// replace rewrites each placeholder with what to(name, type) returns. Braces whose "type" isn't a
// DuckDB type are struct literals and stay as written. A placeholder's type is spliced into the SQL, so
// only types of the strict form typeRe allows get here.
func replace(sql string, to func(name, typ string) string) string {
	out, _ := replaceSpans(sql, to)
	return out
}

// span is a placeholder sql[from:to] that became out[outFrom:outTo].
type span struct{ from, to, outFrom, outTo int }

// replaceSpans is replace, with where each placeholder went.
func replaceSpans(sql string, to func(name, typ string) string) (string, []span) {
	var sb strings.Builder
	var spans []span
	last := 0
	for _, m := range placeholderRe.FindAllStringSubmatchIndex(sql, -1) {
		typ := sql[m[4]:m[5]]
		if !isType(typ) {
			continue
		}
		sb.WriteString(sql[last:m[0]])
		r := to(sql[m[2]:m[3]], strings.TrimSpace(typ))
		spans = append(spans, span{from: m[0], to: m[1], outFrom: sb.Len(), outTo: sb.Len() + len(r)})
		sb.WriteString(r)
		last = m[1]
	}
	sb.WriteString(sql[last:])
	return sb.String(), spans
}

// origin is the byte offset in the SQL as written of byte offset pos of its rewrite: inside a
// placeholder's rewrite, where the placeholder starts.
func origin(spans []span, pos int) int {
	delta := 0
	for _, sp := range spans {
		if pos < sp.outFrom {
			break
		}
		if pos < sp.outTo {
			return sp.from
		}
		delta = sp.outTo - sp.to
	}
	return pos - delta
}

// Bind is sql with each placeholder as CAST($name AS Type), ready to run with the values as
// duck.Params.
func Bind(sql string) string {
	out, _ := bind(sql)
	return out
}

func bind(sql string) (string, []span) {
	return replaceSpans(sql, func(name, typ string) string { return "CAST($" + name + " AS " + typ + ")" })
}

// WithDefaults is sql with each placeholder as a typed NULL, for checks that need a runnable statement
// (DESCRIBE, dependencies) but have no values.
func WithDefaults(sql string) string {
	return replace(sql, func(_, typ string) string { return "CAST(NULL AS " + typ + ")" })
}

// WithDefaultsOrigin is WithDefaults, and the byte offset in sql of a byte offset of its rewrite.
func WithDefaultsOrigin(sql string) (string, func(pos int) int) {
	out, spans := replaceSpans(sql, func(_, typ string) string { return "CAST(NULL AS " + typ + ")" })
	return out, func(pos int) int { return origin(spans, pos) }
}

// MacroParam is the table-macro parameter standing for placeholder name. Prefixed with $: inside a
// macro, a parameter shadows a column of the same name, so {region:VARCHAR} filtering a region column
// would otherwise compare the parameter with itself.
func MacroParam(name string) string { return duck.Ident("$" + name) }

// MacroBody is a parameterized analysis's SQL as the body of a table macro: each placeholder becomes
// its macro parameter (MacroParam), cast to its type.
func MacroBody(sql string) string {
	return replace(sql, func(name, typ string) string { return "CAST(" + MacroParam(name) + " AS " + typ + ")" })
}

// Call is how to read a parameterized analysis (a table macro): name(<p1>, <p2>, …), each argument
// either the placeholder of the same name (placeholders true, for queries that send values) or a typed
// NULL (for DESCRIBE).
func Call(macro string, params []Param, placeholders bool) string {
	var sb strings.Builder
	sb.WriteString(duck.Ident(macro))
	sb.WriteByte('(')
	for i, p := range params {
		if i > 0 {
			sb.WriteString(", ")
		}
		if placeholders {
			fmt.Fprintf(&sb, "{%s:%s}", p.Name, p.Type)
		} else {
			fmt.Fprintf(&sb, "CAST(NULL AS %s)", p.Type)
		}
	}
	sb.WriteString(")")
	return sb.String()
}

// CheckParams refuses names that aren't identifiers and oversized values.
func CheckParams(params map[string]string) error {
	if len(params) > maxParams {
		return apperr.Invalid("At most %d parameters", maxParams)
	}
	for k, v := range params {
		if !paramName.MatchString(k) {
			return apperr.Invalid("Parameter names are identifiers: %s", k)
		}
		if len(v) > maxParamValue {
			return apperr.Invalid("Parameter %s is longer than %d", k, maxParamValue)
		}
	}
	return nil
}
