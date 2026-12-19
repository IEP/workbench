package cube

import (
	"strings"
	"testing"
)

const eiYAML = `
name: ei
sql_table: ei_series
panel:
  entity: country
  time: year
  measure: sheet
  value: value
  unit: unit
  measures:
    co2:       { from: "CO2 from Energy", unit: Mt }
    solar_twh: { from: "Solar generation", unit: TWh }
    elec_twh:  { from: "Electricity generation", unit: TWh }
    ci:        { from: "Carbon intensity", unit: t/TJ, additive: false }
measures:
  - { name: share_solar, type: number, sql: "100.0 * {solar_twh} / {elec_twh}" }
pre_aggregations:
  - { name: by_year, measures: [co2, solar_twh, elec_twh], dimensions: [entity, year] }
`

func TestPanelDerivesMembers(t *testing.T) {
	s := schema(t, eiYAML)
	m := s["ei"]
	var dims, measures []string
	for _, d := range m.Dimensions {
		dims = append(dims, d.Name+":"+d.Type)
	}
	for _, x := range m.Measures {
		measures = append(measures, x.Name+":"+x.Type+":"+x.Unit)
	}
	if got := strings.Join(dims, " "); got != "entity:string year:number" {
		t.Fatalf("dimensions: %s", got)
	}
	if got := strings.Join(measures, " "); got != "share_solar:number: co2:sum:Mt solar_twh:sum:TWh elec_twh:sum:TWh ci:max:t/TJ" {
		t.Fatalf("measures: %s", got)
	}
	c, err := Compile(s, Query{
		Measures: []string{"ei.co2", "ei.wind_generation"}, Dimensions: []string{"ei.year"},
		Filters: []Filter{{Member: "ei.entity", Operator: OpEquals, Values: []string{"Indonesia"}}},
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT
  "ei"."year" AS "ei.year",
  sum("ei"."value") FILTER (WHERE "ei"."sheet" = 'CO2 from Energy') AS "ei.co2",
  sum("ei"."value") FILTER (WHERE regexp_replace(trim(regexp_replace(lower("ei"."sheet"), '[^a-z0-9]+', '_', 'g'), '_'), '^([0-9])', '_\1') = 'wind_generation') AS "ei.wind_generation"
FROM "ei_series" AS "ei"
WHERE "ei"."country" = {cube__p1:VARCHAR}
GROUP BY ALL
ORDER BY "ei.year" ASC NULLS LAST`
	if c.SQL != want {
		t.Fatalf("got\n%s", c.SQL)
	}
	if c.Columns[1].Unit != "Mt" {
		t.Fatalf("columns: %+v", c.Columns)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Wind generation":  "wind_generation",
		"CO2 from Energy":  "co2_from_energy",
		"  2nd -- tier!! ": "_2nd_tier",
		"Électricité":      "lectricit",
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPanelChecks(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"missing column": {"name: p\nsql_table: t\npanel:\n  entity: c\n  time: y\n  measure: m\n", "panel needs value"},
		"entities":       {"name: p\nsql_table: t\npanel: {entity: c, time: y, measure: m, value: v, entities: names}\n", "panel entities: 'names' isn't known"},
		"group clash":    {"name: p\nsql_table: t\npanel: {entity: c, time: y, measure: m, value: v, entities: registry}\ndimensions:\n  - {name: group, sql: g, type: string}\n", "line 5: 'group' is also derived from the panel block"},
		"clash":          {"name: p\nsql_table: t\npanel: {entity: c, time: y, measure: m, value: v}\ndimensions:\n  - {name: year, sql: y, type: number}\n", "line 5: 'year' is also derived from the panel block"},
		"no from":        {"name: p\nsql_table: t\npanel:\n  entity: c\n  time: y\n  measure: m\n  value: v\n  measures:\n    co2: {unit: Mt}\n", "line 9: panel measure 'co2' needs from"},
		"non-additive rollup": {
			"name: p\nsql_table: t\npanel:\n  entity: c\n  time: y\n  measure: m\n  value: v\n  measures:\n    ci: {from: CI, additive: false}\npre_aggregations:\n  - {name: r, measures: [ci], dimensions: [year]}\n",
			"'ci' isn't additive, so it can't be rolled up over entities",
		},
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
	if _, err := Parse("name: p\nsql_table: t\npanel:\n  entity: c\n  measures:\n    co2: {form: X}\n"); err == nil || !strings.Contains(err.Error(), "unknown key 'form' in panel measure 'co2'") {
		t.Fatalf("unknown key: %v", err)
	}
}

func TestPanelRefusesNonAdditiveOverEntities(t *testing.T) {
	s := schema(t, eiYAML)
	_, err := Compile(s, Query{Measures: []string{"ei.ci"}, Dimensions: []string{"ei.year"}}, Options{})
	if err == nil || !strings.Contains(err.Error(), "'ei.ci' isn't additive") || !strings.Contains(err.Error(), "add ei.entity as a dimension") {
		t.Fatalf("got %v", err)
	}
	for _, q := range []Query{
		{Measures: []string{"ei.ci"}, Dimensions: []string{"ei.entity", "ei.year"}},
		{Measures: []string{"ei.ci"}, Dimensions: []string{"ei.year"}, Filters: []Filter{{Member: "ei.entity", Operator: OpEquals, Values: []string{"IDN"}}}},
	} {
		if _, err := Compile(s, q, Options{}); err != nil {
			t.Fatalf("%v: %v", q, err)
		}
	}
}

func TestCompilePerRowModifiers(t *testing.T) {
	s := schema(t, eiYAML)
	c, err := Compile(s, Query{
		Measures:   []string{"ei.co2:yoy", "ei.co2:index( 1990 )", "ei.co2"},
		Dimensions: []string{"ei.entity", "ei.year"},
		Filters: []Filter{
			{Member: "ei.year", Operator: OpGte, Values: []string{"2000"}},
			{Member: "ei.entity", Operator: OpEquals, Values: []string{"IDN", "VNM"}},
		},
		Order: []Order{{Member: "ei.co2:index(1990)", Desc: true}},
		Limit: 10,
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := `WITH base AS (
  SELECT
    "ei"."country" AS "ei.entity",
    "ei"."year" AS "ei.year",
    sum("ei"."value") FILTER (WHERE "ei"."sheet" = 'CO2 from Energy') AS "ei.co2"
  FROM "ei_series" AS "ei"
  WHERE "ei"."country" IN ({cube__p1:VARCHAR}, {cube__p2:VARCHAR})
  GROUP BY ALL
),
series AS (
  SELECT
    base.*,
    CASE WHEN lag("ei.year") OVER (PARTITION BY "ei.entity" ORDER BY "ei.year") = "ei.year" - 1 THEN 100.0 * ("ei.co2" - lag("ei.co2") OVER (PARTITION BY "ei.entity" ORDER BY "ei.year")) / nullif(lag("ei.co2") OVER (PARTITION BY "ei.entity" ORDER BY "ei.year"), 0) END AS "ei.co2:yoy",
    100.0 * "ei.co2" / nullif(max("ei.co2") FILTER (WHERE "ei.year" = 1990) OVER (PARTITION BY "ei.entity"), 0) AS "ei.co2:index(1990)"
  FROM base
)
SELECT
  "ei.entity",
  "ei.year",
  "ei.co2:yoy",
  "ei.co2:index(1990)",
  "ei.co2"
FROM series
WHERE "ei.year" >= {cube__p3:DOUBLE}
ORDER BY "ei.co2:index(1990)" DESC NULLS LAST
LIMIT 10`
	if c.SQL != want {
		t.Fatalf("got\n%s", c.SQL)
	}
	var titles []string
	for _, col := range c.Columns {
		titles = append(titles, col.Key+"="+col.Title)
	}
	if got := strings.Join(titles, "; "); got != "ei.entity=Entity; ei.year=Year; ei.co2:yoy=CO2 from Energy (YoY %); ei.co2:index(1990)=CO2 from Energy (index, 1990 = 100); ei.co2=CO2 from Energy" {
		t.Fatalf("columns: %s", got)
	}
}

func TestCompilePerEntityModifiers(t *testing.T) {
	s := schema(t, eiYAML)
	c, err := Compile(s, Query{
		Measures:   []string{"ei.co2:cagr(2015, 2025)", "ei.co2:peak_year", "ei.share_solar:years_between(1,10)"},
		Dimensions: []string{"ei.entity"},
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{
		`"ei"."year" AS "ei.year"`,
		`(100.0 * sum("ei"."value") FILTER (WHERE "ei"."sheet" = 'Solar generation') / sum("ei"."value") FILTER (WHERE "ei"."sheet" = 'Electricity generation')) AS "ei.share_solar"`,
		`power(max("ei.co2") FILTER (WHERE "ei.year" = 2025) / max("ei.co2") FILTER (WHERE "ei.year" = 2015), 1.0 / (2025 - 2015))`,
		`first("ei.year" ORDER BY "ei.co2" DESC NULLS LAST, "ei.year")`,
		`min("ei.year") FILTER (WHERE "ei.share_solar" > 10) - min("ei.year") FILTER (WHERE "ei.share_solar" > 1) AS "ei.share_solar:years_between(1,10)"`,
		"FROM base\nGROUP BY ALL\nORDER BY \"ei.co2:cagr(2015,2025)\" DESC NULLS LAST",
	} {
		if !strings.Contains(c.SQL, part) {
			t.Fatalf("missing %s in\n%s", part, c.SQL)
		}
	}
	if len(c.Columns) != 4 || c.Columns[0].Key != "ei.entity" || c.Columns[1].Key != "ei.co2:cagr(2015,2025)" {
		t.Fatalf("columns: %+v", c.Columns)
	}
}

func TestModifierRules(t *testing.T) {
	s := schema(t, customersYAML, ordersYAML, eiYAML)
	cases := map[string]struct {
		q    Query
		want string
	}{
		"mixing":        {Query{Measures: []string{"ei.co2:yoy", "ei.co2:peak"}, Dimensions: []string{"ei.entity", "ei.year"}}, "'ei.co2:yoy' gives a row per year and 'ei.co2:peak' one per entity: ask for them in two queries"},
		"no year":       {Query{Measures: []string{"ei.co2:yoy"}, Dimensions: []string{"ei.entity"}}, "'ei.co2:yoy' compares years: add ei.year to the dimensions"},
		"rank entity":   {Query{Measures: []string{"ei.co2:rank"}, Dimensions: []string{"ei.year"}}, "add ei.entity to the dimensions"},
		"not a panel":   {Query{Measures: []string{"orders.revenue:yoy"}}, "'orders' isn't one"},
		"unknown":       {Query{Measures: []string{"ei.co2:growth"}}, "'growth' isn't a modifier"},
		"bad year":      {Query{Measures: []string{"ei.co2:index(next)"}, Dimensions: []string{"ei.year"}}, "'next' isn't a year"},
		"years order":   {Query{Measures: []string{"ei.co2:cagr(2025,2015)"}}, "the first year must come before the second"},
		"arg count":     {Query{Measures: []string{"ei.co2:cagr(2015)"}}, "cagr takes 2 argument(s), as in cagr(2015,2025)"},
		"plain + ent":   {Query{Measures: []string{"ei.co2:peak", "ei.co2"}, Dimensions: []string{"ei.entity"}}, "'ei.co2' has a value per year"},
		"filter on mod": {Query{Measures: []string{"ei.co2:yoy"}, Filters: []Filter{{Member: "ei.co2:yoy", Operator: OpGt, Values: []string{"1"}}}}, "can't filter on 'ei.co2:yoy'"},
		"non-additive":  {Query{Measures: []string{"ei.ci:peak"}}, "'ei.ci' isn't additive"},
		"infinite":      {Query{Measures: []string{"ei.co2:first_year_above(Inf)"}}, "'Inf' isn't a number"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Compile(s, c.q, Options{})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
	// Arguments are written back as Go formats them: they go into the SQL.
	c, err := Compile(s, Query{
		Measures: []string{"ei.co2:index(+1990)", "ei.co2:yoy"}, Dimensions: []string{"ei.entity", "ei.year"},
		Order: []Order{{Member: "ei.co2:index( 1990 )"}},
	}, Options{})
	if err != nil || c.Columns[2].Key != "ei.co2:index(1990)" || !strings.Contains(c.SQL, `= 1990) OVER`) {
		t.Fatalf("%v %+v", err, c.Columns)
	}
	// share_of needs no year.
	if _, err := Compile(s, Query{Measures: []string{"ei.solar_twh:share_of(elec_twh)"}, Dimensions: []string{"ei.entity"}}, Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestModifiersServeStageOneFromRollup(t *testing.T) {
	s := schema(t, eiYAML)
	opts := Options{Rollups: map[string]RollupState{RollupTable("ei", "by_year"): {Ready: true}}}
	c, err := Compile(s, Query{
		Measures: []string{"ei.co2:yoy"}, Dimensions: []string{"ei.entity", "ei.year"},
		Filters: []Filter{{Member: "ei.year", Operator: OpGte, Values: []string{"2000"}}},
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if c.PreAggregation != "ei.by_year" || !strings.Contains(c.SQL, `FROM "ei__by_year" AS "r"`) {
		t.Fatalf("not served from the rollup (%q):\n%s", c.PreAggregation, c.SQL)
	}
}
