package cube

import (
	"strings"
	"testing"
	"time"
)

const ordersYAML = `
name: orders
sql_table: orders
joins:
  - name: customers
    relationship: many_to_one
    sql: "{CUBE}.customer_id = {customers}.id"
dimensions:
  - { name: id, sql: id, type: number, primary_key: true }
  - { name: status, sql: status, type: string }
  - { name: created_at, sql: created_at, type: time }
  - { name: big, sql: "{CUBE}.amount > 100", type: boolean }
measures:
  - { name: count, type: count }
  - { name: revenue, sql: amount, type: sum }
  - { name: avg_amount, sql: amount, type: avg }
  - { name: buyers, sql: customer_id, type: count_distinct }
  - { name: aov, type: number, sql: "{revenue} / NULLIF({count}, 0)" }
segments:
  - { name: completed, sql: "{CUBE}.status = 'completed'" }
pre_aggregations:
  - name: daily
    measures: [count, revenue, avg_amount]
    dimensions: [status, customers.country]
    time_dimension: created_at
    granularity: day
`

const customersYAML = `
name: customers
sql: SELECT * FROM people WHERE kind = 'customer'
dimensions:
  - { name: id, sql: id, type: number, primary_key: true }
  - { name: country, sql: country, type: string }
measures:
  - { name: count, type: count }
`

func schema(t *testing.T, docs ...string) Schema {
	t.Helper()
	s := Schema{}
	var models []Model
	for _, d := range docs {
		m, err := Parse(d)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		models = append(models, m)
		s[m.Name] = &models[len(models)-1]
	}
	for _, m := range models {
		if ps := Check(m, s); len(ps) > 0 {
			t.Fatalf("check %s: %v", m.Name, ps)
		}
	}
	return s
}

func TestParseReportsUnknownKeysWithLines(t *testing.T) {
	_, err := Parse("name: x\nsql_table: t\ndimensions:\n  - name: a\n    sql: a\n    typ: string\n")
	if err == nil || !strings.Contains(err.Error(), "line 6: unknown key 'typ'") {
		t.Fatalf("got %v", err)
	}
	_, err = Parse("name: x\nsql_tabel: t\n")
	if err == nil || !strings.Contains(err.Error(), "line 2: unknown key 'sql_tabel' in a cube") {
		t.Fatalf("got %v", err)
	}
	_, err = Parse("name: [unclosed\n")
	if err == nil || !strings.Contains(err.Error(), "line") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckFindsMistakes(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"no source":      {"name: x\n", "give the cube's data"},
		"both sources":   {"name: x\nsql_table: t\nsql: SELECT 1\n", "not both"},
		"duplicate name": {"name: x\nsql_table: t\ndimensions:\n  - {name: a, sql: a, type: string}\nmeasures:\n  - {name: a, type: count}\n", "line 6: 'a' is already defined on line 4"},
		"bad type":       {"name: x\nsql_table: t\ndimensions:\n  - {name: a, sql: a, type: text}\n", "type must be one of"},
		"unknown ref":    {"name: x\nsql_table: t\ndimensions:\n  - {name: a, sql: \"{nope} + 1\", type: number}\n", "{nope} in cube 'x' is neither"},
		"loop":           {"name: x\nsql_table: t\ndimensions:\n  - {name: a, sql: \"{b}\", type: number}\n  - {name: b, sql: \"{a}\", type: number}\n", "refers to itself"},
		"measure in dim": {"name: x\nsql_table: t\ndimensions:\n  - {name: a, sql: \"{c}\", type: number}\nmeasures:\n  - {name: c, type: count}\n", "only number measures may use other measures"},
		"placeholder":    {"name: x\nsql_table: t\ndimensions:\n  - {name: a, sql: \"{r:VARCHAR}\", type: string}\n", "cubes can't have parameters"},
		"one to many":    {"name: x\nsql_table: t\njoins:\n  - {name: y, relationship: one_to_many, sql: \"1=1\"}\n", "relationship must be many_to_one or one_to_one"},
		"missing join":   {"name: x\nsql_table: t\njoins:\n  - {name: y, relationship: many_to_one, sql: \"1=1\"}\n", "there is no cube named 'y'"},
		"preagg number":  {"name: x\nsql_table: t\nmeasures:\n  - {name: c, type: count}\n  - {name: n, type: number, sql: \"{c} * 2\"}\npre_aggregations:\n  - {name: p, measures: [n]}\n", "is a number measure"},
		"preagg gran":    {"name: x\nsql_table: t\ndimensions:\n  - {name: d, sql: d, type: time}\nmeasures:\n  - {name: c, type: count}\npre_aggregations:\n  - {name: p, measures: [c], time_dimension: d}\n", "granularity must be one of"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m, err := Parse(c.yaml)
			if err != nil {
				t.Fatal(err)
			}
			ps := Check(m, Schema{})
			if len(ps) == 0 || !strings.Contains(ps.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, ps)
			}
		})
	}
}

func TestCompileRawQuery(t *testing.T) {
	s := schema(t, customersYAML, ordersYAML)
	c, err := Compile(s, Query{
		Measures:       []string{"orders.revenue", "orders.aov"},
		Dimensions:     []string{"customers.country"},
		TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", Granularity: "month", DateRange: []string{"2026-01-01", "2026-03-31"}}},
		Filters: []Filter{
			{Member: "orders.status", Operator: OpEquals, Values: []string{"paid", "shipped"}},
			{Member: "orders.revenue", Operator: OpGt, Values: []string{"10"}},
		},
		Segments: []string{"orders.completed"},
		Limit:    100,
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT
  "customers"."country" AS "customers.country",
  date_trunc('month', "orders"."created_at") AS "orders.created_at.month",
  sum("orders"."amount") AS "orders.revenue",
  (sum("orders"."amount") / NULLIF(count(*), 0)) AS "orders.aov"
FROM "orders" AS "orders"
LEFT JOIN (
SELECT * FROM people WHERE kind = 'customer'
) AS "customers" ON "orders".customer_id = "customers".id
WHERE "orders"."status" IN ({cube__p1:VARCHAR}, {cube__p2:VARCHAR})
  AND ("orders"."created_at" >= {cube__p4:TIMESTAMP} AND "orders"."created_at" < {cube__p5:DATE} + INTERVAL 1 DAY)
  AND ("orders".status = 'completed')
GROUP BY ALL
HAVING sum("orders"."amount") > {cube__p3:DOUBLE}
ORDER BY "orders.created_at.month" ASC NULLS LAST
LIMIT 100`
	if c.SQL != want {
		t.Fatalf("SQL:\n%s\nwant:\n%s", c.SQL, want)
	}
	if c.Params["cube__p1"] != "paid" || c.Params["cube__p3"] != "10" || c.Params["cube__p5"] != "2026-03-31" {
		t.Fatalf("params %v", c.Params)
	}
	if len(c.Columns) != 4 || c.Columns[1].Key != "orders.created_at.month" || c.Columns[1].Kind != KindTime {
		t.Fatalf("columns %+v", c.Columns)
	}
	if c.PreAggregation != "" {
		t.Fatal("no rollups were offered")
	}
}

func TestCompileRefusesFanOutAndNoPath(t *testing.T) {
	s := schema(t, customersYAML, ordersYAML)
	_, err := Compile(s, Query{Measures: []string{"orders.count", "customers.count"}}, Options{})
	if err == nil || !strings.Contains(err.Error(), "counted once per 'orders' row") {
		t.Fatalf("got %v", err)
	}
	_, err = Compile(s, Query{Measures: []string{"customers.count"}, Dimensions: []string{"orders.status"}}, Options{})
	if err == nil || !strings.Contains(err.Error(), "no join path") {
		t.Fatalf("got %v", err)
	}
	// Without measures, the root is whichever cube reaches the others.
	c, err := Compile(s, Query{Dimensions: []string{"customers.country", "orders.status"}}, Options{})
	if err != nil || !strings.Contains(c.SQL, `FROM "orders" AS "orders"`) {
		t.Fatalf("got %v\n%s", err, c.SQL)
	}
}

func TestCompileValuesNeverReachTheSQL(t *testing.T) {
	s := schema(t, customersYAML, ordersYAML)
	evil := "x'); DROP TABLE orders; --{a:INT}"
	c, err := Compile(s, Query{Measures: []string{"orders.count"}, Filters: []Filter{{Member: "orders.status", Operator: OpContains, Values: []string{evil}}}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.SQL, "DROP") || c.Params["cube__p1"] != evil {
		t.Fatalf("%s %v", c.SQL, c.Params)
	}
}

func TestRollupMatching(t *testing.T) {
	s := schema(t, customersYAML, ordersYAML)
	ready := Options{Rollups: map[string]RollupState{"orders__daily": {Ready: true, RefreshedAt: time.Unix(1, 0)}}}
	cases := []struct {
		name string
		q    Query
		use  bool
	}{
		{"month from day", Query{Measures: []string{"orders.revenue", "orders.count"}, TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", Granularity: "month"}}}, true},
		{"joined dim", Query{Measures: []string{"orders.avg_amount"}, Dimensions: []string{"customers.country"}}, true},
		{"number from parts", Query{Measures: []string{"orders.aov"}, Dimensions: []string{"orders.status"}}, true},
		{"aligned range", Query{Measures: []string{"orders.count"}, TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", DateRange: []string{"2026-01-01", "2026-01-31"}}}}, true},
		{"filter on rollup dim", Query{Measures: []string{"orders.count"}, Filters: []Filter{{Member: "orders.status", Operator: OpEquals, Values: []string{"paid"}}}}, true},
		{"hour finer than day", Query{Measures: []string{"orders.count"}, TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", Granularity: "hour"}}}, false},
		{"unaligned range", Query{Measures: []string{"orders.count"}, TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", DateRange: []string{"2026-01-01 12:00:00", "2026-01-31"}}}}, false},
		{"dim not in rollup", Query{Measures: []string{"orders.count"}, Dimensions: []string{"orders.id"}}, false},
		{"measure not in rollup", Query{Measures: []string{"orders.buyers"}}, false},
		{"segment", Query{Measures: []string{"orders.count"}, Segments: []string{"orders.completed"}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Compile(s, c.q, ready)
			if err != nil {
				t.Fatal(err)
			}
			if (got.PreAggregation != "") != c.use {
				t.Fatalf("pre-aggregation %q, want used=%v\n%s", got.PreAggregation, c.use, got.SQL)
			}
			if c.use && !strings.Contains(got.SQL, `FROM "orders__daily" AS "r"`) {
				t.Fatalf("SQL:\n%s", got.SQL)
			}
		})
	}
	// Not ready: never served from it.
	got, _ := Compile(s, cases[0].q, Options{Rollups: map[string]RollupState{"orders__daily": {}}})
	if got.PreAggregation != "" {
		t.Fatal("served from a rollup that isn't built")
	}
}

func TestRollupSQLAndServedQuery(t *testing.T) {
	s := schema(t, customersYAML, ordersYAML)
	sql, err := RollupSQL(s, "orders", s["orders"].PreAggregations[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`date_trunc('day', "orders"."created_at") AS "orders.created_at.day"`,
		`sum("orders"."amount") AS "orders.avg_amount__sum"`,
		`count("orders"."amount") AS "orders.avg_amount__count"`,
		`"customers"."country" AS "customers.country"`,
		"LEFT JOIN",
		"GROUP BY ALL",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("missing %q in\n%s", want, sql)
		}
	}
	c, err := Compile(s, Query{
		Measures:       []string{"orders.count", "orders.avg_amount"},
		TimeDimensions: []TimeDimension{{Dimension: "orders.created_at", Granularity: "year"}},
	}, Options{Rollups: map[string]RollupState{"orders__daily": {Ready: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`date_trunc('year', "r"."orders.created_at.day") AS "orders.created_at.year"`,
		`coalesce(sum("r"."orders.count"), 0) AS "orders.count"`,
		`(sum("r"."orders.avg_amount__sum") / nullif(sum("r"."orders.avg_amount__count"), 0)) AS "orders.avg_amount"`,
	} {
		if !strings.Contains(c.SQL, want) {
			t.Fatalf("missing %q in\n%s", want, c.SQL)
		}
	}
}

func TestDerivableAndAlignment(t *testing.T) {
	if derivable("week", "month") || !derivable("day", "week") || !derivable("month", "year") || derivable("day", "hour") {
		t.Fatal("derivable")
	}
	if !alignedStart("2026-04-01", "quarter") || alignedStart("2026-05-01", "quarter") {
		t.Fatal("aligned start")
	}
	if !alignedEnd("2026-06-30", "quarter") || alignedEnd("2026-06-29", "quarter") || alignedEnd("2026-06-30 23:59:59", "day") {
		t.Fatal("aligned end")
	}
	// 2026-01-05 is a Monday.
	if !alignedStart("2026-01-05", "week") || alignedStart("2026-01-06", "week") {
		t.Fatal("weeks start on Monday")
	}
}
