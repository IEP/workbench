package query

import (
	"strings"
	"testing"
)

func TestNamesInOrder(t *testing.T) {
	got := Names("SELECT * FROM t WHERE r = {region:VARCHAR} AND d >= { since : DATE } OR r = {region:VARCHAR}")
	if strings.Join(got, ",") != "region,since" {
		t.Fatal(got)
	}
	if got := Placeholders("WHERE id IN {ids:INTEGER[]}"); len(got) != 1 || got[0].Type != "INTEGER[]" {
		t.Fatal(got)
	}
	if got := Names("SELECT map {'a': 1}, {'k': 1}"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestCheckParams(t *testing.T) {
	if CheckParams(map[string]string{"a&b": "1"}) == nil {
		t.Error("bad name accepted")
	}
	if CheckParams(map[string]string{"x": strings.Repeat("v", 10_001)}) == nil {
		t.Error("long value accepted")
	}
	if err := CheckParams(map[string]string{"ok_1": "v"}); err != nil {
		t.Error(err)
	}
}

func TestRewrites(t *testing.T) {
	for _, c := range []struct {
		fn   func(string) string
		in   string
		want string
	}{
		{Bind, "x = {r:VARCHAR} AND y < {n: DECIMAL(18, 2)}", "x = CAST($r AS VARCHAR) AND y < CAST($n AS DECIMAL(18, 2))"},
		{WithDefaults, "x = {r:VARCHAR}", "x = CAST(NULL AS VARCHAR)"},
		{MacroBody, "x = {r:VARCHAR}", `x = CAST("$r" AS VARCHAR)`},
	} {
		if got := c.fn(c.in); got != c.want {
			t.Errorf("%q: %q", c.in, got)
		}
	}
	// A type is spliced into SQL: only DuckDB type names make placeholders. Anything else (a struct
	// literal, or text trying to escape) stays as written.
	for _, kept := range []string{"{x:VARCHAR) OR (1=1}", "{k: 1}", "{k: 'x'}", "{x:INT; DROP TABLE t}", "{k: amount}"} {
		if got := Bind("SELECT " + kept); got != "SELECT "+kept {
			t.Errorf("%s: %q", kept, got)
		}
		if names := Names(kept); len(names) != 0 {
			t.Errorf("%s: placeholders %v", kept, names)
		}
	}
	if got := Bind("{d: timestamp with time zone} {l:integer[]}"); got != "CAST($d AS timestamp with time zone) CAST($l AS integer[])" {
		t.Error(got)
	}
	ps := []Param{{"region", "VARCHAR"}, {"n", "INTEGER"}}
	if got := Call("daily", ps, true); got != `"daily"({region:VARCHAR}, {n:INTEGER})` {
		t.Error(got)
	}
	if got := Call("daily", ps[:1], false); got != `"daily"(CAST(NULL AS VARCHAR))` {
		t.Error(got)
	}
}
