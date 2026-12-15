package analysis

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/domain/entities"
)

func TestParseTree(t *testing.T) {
	ref := func(cat, schema, name string) string {
		return `{"type":"BASE_TABLE","catalog_name":"` + cat + `","schema_name":"` + schema + `","table_name":"` + name + `","query_location":1}`
	}
	fn := func(name string) string {
		return `{"type":"TABLE_FUNCTION","function":{"type":"FUNCTION","function_name":"` + name + `"}}`
	}
	tree := func(from string) string {
		return `{"error":false,"statements":[{"node":{"type":"SELECT_NODE","cte_map":{"map":[{"key":"G","value":{"query_node":` +
			`{"type":"SELECT_NODE","cte_map":{"map":[]},"from_table":` + ref("", "", "goal") + `}}}]},"from_table":` + from + `}}]}`
	}
	objs := []object{{Name: "by_region", Engine: EngineView}, {Name: "goal", Engine: EngineTable}, {Name: "par", Engine: EngineMacro}}
	join := `{"type":"JOIN","left":[` + ref("", "", "BY_REGION") + `,` + ref("ws", "main", "goal") + `,` + ref("", "", "g") + `],"right":[` +
		fn("read_csv") + `,` + fn("Par") + `]}`
	f, err := parseTree(tree(join), "ws", objs)
	if err != nil {
		t.Fatal(err)
	}
	// Names as the catalog has them; the CTE g isn't a table (case-insensitively); the macro is.
	if !slices.Equal(f.Tables, []string{"goal", "by_region", "par"}) || !slices.Equal(f.Functions, []string{"read_csv"}) {
		t.Fatalf("found %+v", f)
	}
	for _, other := range []string{ref("", "information_schema", "tables"), ref("other", "main", "t"), ref("ws", "temp", "t")} {
		if _, err := parseTree(tree(other), "ws", objs); err == nil || !strings.Contains(err.Error(), "only read tables of this workspace") {
			t.Fatalf("%s: %v", other, err)
		}
	}
	dml := `{"error":false,"statements":[{"node":{"type":"SELECT_NODE","cte_map":{"map":[{"key":"d","value":{"query_node":{"type":"DELETE_QUERY_NODE"}}}]}}}]}`
	if _, err := parseTree(dml, "ws", objs); err == nil || !strings.Contains(err.Error(), "can't change data (found DELETE") {
		t.Fatalf("dml: %v", err)
	}
	if _, err := parseTree(`{"error":true,"error_message":"Only SELECT statements can be serialized to json!"}`, "ws", objs); err == nil ||
		!strings.HasPrefix(err.Error(), notAnalysis) {
		t.Fatalf("not a select: %v", err)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"  SELECT 1;  \n": "SELECT 1",
		"SELECT 1 ; ;":    "SELECT 1",
		"":                "",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindLoop(t *testing.T) {
	graph := map[string][]string{"by_region": {"orders"}, "vs_goal": {"by_region", "goal"}, "goal": {"goals"}}
	if got := findLoop(graph, "by_region", []string{"vs_goal"}); strings.Join(got, " → ") != "by_region → vs_goal → by_region" {
		t.Fatalf("loop: %v", got)
	}
	if got := findLoop(graph, "by_region", []string{"orders"}); got != nil {
		t.Fatalf("no loop expected: %v", got)
	}
}

func TestDownstreamDeepestFirst(t *testing.T) {
	all := []entities.Analysis{
		{Name: "by_region", DependsOn: []string{"orders"}},
		{Name: "goal", DependsOn: []string{"goals"}},
		{Name: "vs_goal", DependsOn: []string{"by_region", "goal"}},
	}
	if got := downstream("orders", all); !slices.Equal(got, []string{"vs_goal", "by_region"}) {
		t.Fatalf("downstream = %v", got)
	}
	if got := downstream("vs_goal", all); len(got) != 0 {
		t.Fatalf("downstream of a leaf = %v", got)
	}
}

func TestCheckParams(t *testing.T) {
	sql := "SELECT * FROM t WHERE region = {region:VARCHAR} AND n > {n:UTINYINT}"
	if err := checkParams(sql, entities.MaterializeView); err != nil {
		t.Fatal(err)
	}
	err := checkParams(sql, entities.MaterializeTable)
	want := "A table analysis can't use query parameters ({region}, {n}): there'd be no values to refresh with. " +
		"Save it as a view: other SQL then reads it as name(region, n)"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
}

func TestProfileSQLAndParse(t *testing.T) {
	cols := []Column{{Name: "s", Type: "VARCHAR"}, {Name: "n", Type: "INTEGER"}, {Name: "f", Type: "DOUBLE"}, {Name: "a", Type: "UTINYINT[]"}, {Name: "m", Type: "DECIMAL(18,3)"}}
	sql := profileSQL("prof", cols)
	for _, part := range []string{
		`WITH sample AS MATERIALIZED (SELECT * FROM "prof" LIMIT 1000001)`, `SELECT count(*) AS "rows"`,
		`count(*) - count("n") AS n1`, `quantile_cont(CAST("n" AS DOUBLE), [0.25, 0.5, 0.75]) AS q1`,
		`approx_count_distinct("a") AS d3`, `{'item': v, 'count': n}`, `quantile_cont(CAST("m" AS DOUBLE)`,
	} {
		if !strings.Contains(sql, part) {
			t.Errorf("missing %q in %s", part, sql)
		}
	}
	for _, absent := range []string{"q0", "t2", "lo3"} {
		if strings.Contains(sql, " AS "+absent) {
			t.Errorf("unexpected %s in %s", absent, sql)
		}
	}
	num := func(s string) json.Number { return json.Number(s) }
	p := parseProfile(map[string]any{
		"rows": "1000001", "n0": "0", "d0": "2", "lo0": "x", "hi0": "y", "t0": []any{map[string]any{"item": "x", "count": "3"}},
		"n1": "1", "d1": "3", "lo1": "1", "hi1": "4", "q1": []any{num("1.5"), nil, num("3")}, "t1": []any{},
		"n2": "0", "d2": "4", "lo2": "0.5", "hi2": "3.5", "q2": nil, "n3": "0", "d3": "3",
	}, cols[:4])
	if p.Rows != MaxProfileRows || !p.Sampled {
		t.Fatalf("rows %d sampled %v", p.Rows, p.Sampled)
	}
	if c := p.Columns[0]; c.Top[0] != (ValueCount{"x", 3}) || c.Quartiles != nil || c.Min.String != "x" {
		t.Fatalf("string column %+v", c)
	}
	if c := p.Columns[1]; c.Nulls != 1 || len(c.Quartiles) != 3 || c.Quartiles[0] != 1.5 || !math.IsNaN(c.Quartiles[1]) {
		t.Fatalf("nullable column %+v (want NaN median)", c)
	}
	if c := p.Columns[2]; len(c.Quartiles) != 3 || !math.IsNaN(c.Quartiles[0]) || c.Top != nil {
		t.Fatalf("float column without values %+v", c)
	}
	if c := p.Columns[3]; c.Min.Valid || c.Top != nil || c.Distinct != 3 {
		t.Fatalf("array column %+v", c)
	}
}

func TestEngineFor(t *testing.T) {
	if engineFor("SELECT {p:INTEGER}", entities.MaterializeView) != EngineMacro || engineFor("SELECT 1", "view") != EngineView ||
		engineFor("SELECT 1", entities.MaterializeTable) != EngineTable {
		t.Fatal("engines")
	}
	// The person's own cast of the region column stays a cast of the column.
	got := createSQL(EngineMacro, "m", `SELECT * FROM t WHERE region = {region:VARCHAR} AND n > {n:INTEGER} `+
		`AND CAST("region" AS VARCHAR) <> {region:VARCHAR}`, true)
	want := `CREATE OR REPLACE MACRO "m"("$region", "$n") AS TABLE SELECT * FROM t WHERE region = CAST("$region" AS VARCHAR) ` +
		`AND n > CAST("$n" AS INTEGER) AND CAST("region" AS VARCHAR) <> CAST("$region" AS VARCHAR)`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
