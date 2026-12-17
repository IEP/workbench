package cube

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

const itPanel = `name: ei
sql_table: ei_series
panel:
  entity: country
  time: year
  measure: sheet
  value: value
  measures:
    co2:       { from: "CO2 from Energy", unit: Mt }
    solar_twh: { from: "Solar generation", unit: TWh }
    elec_twh:  { from: "Electricity generation", unit: TWh }
    ci:        { from: "Carbon intensity", additive: false }
measures:
  - { name: share_solar, type: number, sql: "100.0 * {solar_twh} / {elec_twh}" }
pre_aggregations:
  - { name: by_year, measures: [co2], dimensions: [entity, year] }
`

// seedPanel: A misses 1992 (a gap); A and C tie in 1991 and both peak at 133.1 / 110; B has every year.
func seedPanel(t *testing.T, e env) {
	t.Helper()
	e.sql(t,
		"CREATE TABLE ei_series (country VARCHAR, year INTEGER, sheet VARCHAR, value DOUBLE)",
		`INSERT INTO ei_series VALUES
		  ('A', 1990, 'CO2 from Energy', 100), ('A', 1991, 'CO2 from Energy', 110), ('A', 1993, 'CO2 from Energy', 121),
		  ('A', 1994, 'CO2 from Energy', 133.1),
		  ('B', 1990, 'CO2 from Energy', 50), ('B', 1991, 'CO2 from Energy', 55), ('B', 1992, 'CO2 from Energy', 60),
		  ('B', 1993, 'CO2 from Energy', 66), ('B', 1994, 'CO2 from Energy', 110),
		  ('C', 1991, 'CO2 from Energy', 110), ('C', 1992, 'CO2 from Energy', 90), ('C', 1993, 'CO2 from Energy', 110),
		  ('A', 1990, 'Solar generation', 0.5), ('A', 1991, 'Solar generation', 2), ('A', 1993, 'Solar generation', 12),
		  ('A', 1990, 'Electricity generation', 100), ('A', 1991, 'Electricity generation', 100), ('A', 1993, 'Electricity generation', 100),
		  ('B', 1990, 'Solar generation', 1.5), ('B', 1994, 'Solar generation', 20),
		  ('B', 1990, 'Electricity generation', 100), ('B', 1994, 'Electricity generation', 100),
		  ('A', 1990, 'Carbon intensity', 70), ('B', 1990, 'Carbon intensity', 60),
		  ('A', 1990, 'Wind generation', 3), ('B', 1990, 'Wind generation', 4), ('A', 1990, '2nd-tier Wind!', 7)`,
	)
}

// rows runs sql (with params) and returns its rows as text, NULL for null.
func (e env) rows(t *testing.T, sql string, params map[string]string) [][]string {
	t.Helper()
	res, err := e.queries.RunSmall(e.ctx, e.access, sql, params)
	if err != nil {
		t.Fatalf("run %s: %v", sql, err)
	}
	cells, err := res.Strings()
	if err != nil {
		t.Fatal(err)
	}
	out := make([][]string, len(cells))
	for i, row := range cells {
		for _, c := range row {
			v := "NULL"
			if c.Valid {
				v = c.Text
			}
			out[i] = append(out[i], v)
		}
	}
	return out
}

// sameRows compares two results, numbers within a tolerance.
func sameRows(t *testing.T, what string, got, want [][]string) {
	t.Helper()
	fail := func() { t.Fatalf("%s:\n got %v\nwant %v", what, got, want) }
	if len(got) != len(want) {
		fail()
	}
	for i := range got {
		if len(got[i]) != len(want[i]) {
			fail()
		}
		for j := range got[i] {
			a, b := got[i][j], want[i][j]
			if a == b {
				continue
			}
			x, err1 := strconv.ParseFloat(a, 64)
			y, err2 := strconv.ParseFloat(b, 64)
			if err1 != nil || err2 != nil || math.Abs(x-y) > 1e-9*math.Max(1, math.Abs(y)) {
				fail()
			}
		}
	}
}

func (e env) cubeRows(t *testing.T, q Query) ([][]string, Compiled) {
	t.Helper()
	c, err := e.cubes.Compile(e.ctx, e.access, q)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return e.rows(t, c.SQL, c.Params), c
}

// The reference queries below are written differently from the compiler's (self-joins and subqueries
// instead of windows), so they check the modifiers rather than repeat them.
const handCO2 = `WITH s AS (SELECT country, year, sum(value) AS v FROM ei_series WHERE sheet = 'CO2 from Energy' GROUP BY ALL) `

func TestPanelModifiersAgainstHandWrittenSQL(t *testing.T) {
	e := setup(t)
	seedPanel(t, e)
	if _, err := e.cubes.Create(e.ctx, e.access, itPanel); err != nil {
		t.Fatal(err)
	}
	e.settle(t)
	byEntityYear := []string{"ei.entity", "ei.year"}

	t.Run("pivot", func(t *testing.T) {
		got, _ := e.cubeRows(t, Query{
			Measures: []string{"ei.co2", "ei.wind_generation", "ei._2nd_tier_wind"}, Dimensions: []string{"ei.year"},
			Filters: []Filter{{Member: "ei.entity", Operator: OpEquals, Values: []string{"A"}}},
		})
		sameRows(t, "pivot", got, [][]string{{"1990", "100", "3", "7"}, {"1991", "110", "NULL", "NULL"}, {"1993", "121", "NULL", "NULL"}, {"1994", "133.1", "NULL", "NULL"}})
	})

	t.Run("yoy and diff, with the gap", func(t *testing.T) {
		got, _ := e.cubeRows(t, Query{Measures: []string{"ei.co2:yoy", "ei.co2:diff"}, Dimensions: byEntityYear})
		want := e.rows(t, handCO2+`SELECT a.country, a.year, 100.0 * (a.v / p.v - 1), a.v - p.v
			FROM s a LEFT JOIN s p ON p.country = a.country AND p.year = a.year - 1 ORDER BY a.country, a.year`, nil)
		sameRows(t, "yoy", got, want)
		// A's 1993 follows a missing 1992: no change, rather than a two-year one.
		if got[2][1] != "1993" || got[2][2] != "NULL" || got[2][3] != "NULL" {
			t.Fatalf("gap row: %v", got[2])
		}
	})

	t.Run("index with its base year outside the filter", func(t *testing.T) {
		got, _ := e.cubeRows(t, Query{
			Measures: []string{"ei.co2:index(1990)"}, Dimensions: byEntityYear,
			Filters: []Filter{{Member: "ei.year", Operator: OpGte, Values: []string{"1993"}}},
		})
		want := e.rows(t, handCO2+`SELECT a.country, a.year, 100.0 * a.v / b.v
			FROM s a LEFT JOIN s b ON b.country = a.country AND b.year = 1990 WHERE a.year >= 1993 ORDER BY a.country, a.year`, nil)
		sameRows(t, "index", got, want)
		sameRows(t, "A 1993", got[:1], [][]string{{"A", "1993", "121"}})
	})

	t.Run("rank with ties", func(t *testing.T) {
		got, _ := e.cubeRows(t, Query{Measures: []string{"ei.co2:rank"}, Dimensions: byEntityYear})
		want := e.rows(t, handCO2+`SELECT a.country, a.year, 1 + (SELECT count(*) FROM s b WHERE b.year = a.year AND b.v > a.v)
			FROM s a ORDER BY a.country, a.year`, nil)
		sameRows(t, "rank", got, want)
		// 1991: A and C tie at 110 (both 1), B is third.
		var r1991 []string
		for _, r := range got {
			if r[1] == "1991" {
				r1991 = append(r1991, r[0]+"="+r[2])
			}
		}
		if strings.Join(r1991, " ") != "A=1 B=3 C=1" {
			t.Fatalf("1991 ranks: %v", r1991)
		}
	})

	t.Run("share_of", func(t *testing.T) {
		got, _ := e.cubeRows(t, Query{
			Measures: []string{"ei.solar_twh:share_of(ei.elec_twh)"}, Dimensions: byEntityYear,
			Filters: []Filter{{Member: "ei.entity", Operator: OpEquals, Values: []string{"A"}}},
		})
		sameRows(t, "share_of", got, [][]string{{"A", "1990", "0.5"}, {"A", "1991", "2"}, {"A", "1993", "12"}, {"A", "1994", "NULL"}})
	})

	t.Run("share_of and rank without the year", func(t *testing.T) {
		// One row per entity, over all its years: no hidden year splits the rows.
		got, c := e.cubeRows(t, Query{
			Measures: []string{"ei.solar_twh:share_of(elec_twh)", "ei.co2:rank"}, Dimensions: []string{"ei.entity"},
			Order: []Order{{Member: "ei.entity"}},
		})
		sameRows(t, "per entity", got, [][]string{{"A", "4.833333333333333", "1"}, {"B", "10.75", "2"}, {"C", "NULL", "3"}})
		if c.Columns[1].Key != "ei.solar_twh:share_of(ei.elec_twh)" {
			t.Fatalf("columns: %+v", c.Columns)
		}
	})

	t.Run("cagr, peak and thresholds", func(t *testing.T) {
		got, _ := e.cubeRows(t, Query{
			Measures: []string{"ei.co2:cagr(1990, 1994)", "ei.co2:peak", "ei.co2:peak_year"}, Dimensions: []string{"ei.entity"},
			Order: []Order{{Member: "ei.entity"}},
		})
		want := e.rows(t, handCO2+`SELECT c.country,
			  100.0 * (exp(ln((SELECT v FROM s WHERE country = c.country AND year = 1994) / (SELECT v FROM s WHERE country = c.country AND year = 1990)) / 4) - 1),
			  (SELECT max(v) FROM s WHERE country = c.country),
			  (SELECT min(year) FROM s WHERE country = c.country AND v = (SELECT max(v) FROM s WHERE country = c.country))
			FROM (SELECT DISTINCT country FROM s) c ORDER BY c.country`, nil)
		sameRows(t, "cagr", got, want)
		// C has no 1990: no CAGR. Its peak 110 comes twice; the first year counts.
		if got[2][1] != "NULL" || got[2][3] != "1991" {
			t.Fatalf("C: %v", got[2])
		}

		got, _ = e.cubeRows(t, Query{
			Measures: []string{"ei.share_solar:first_year_above(1)", "ei.share_solar:years_between(1,10)"}, Dimensions: []string{"ei.entity"},
			Order: []Order{{Member: "ei.entity"}},
		})
		want = e.rows(t, `WITH s AS (SELECT country, year, 100.0 * sum(value) FILTER (WHERE sheet = 'Solar generation') / sum(value) FILTER (WHERE sheet = 'Electricity generation') AS share
			  FROM ei_series GROUP BY ALL)
			SELECT c.country, (SELECT min(year) FROM s WHERE country = c.country AND share > 1),
			  (SELECT min(year) FROM s WHERE country = c.country AND share > 10) - (SELECT min(year) FROM s WHERE country = c.country AND share > 1)
			FROM (SELECT DISTINCT country FROM s) c ORDER BY c.country`, nil)
		sameRows(t, "thresholds", got, want)
		sameRows(t, "threshold values", got, [][]string{{"A", "1991", "2"}, {"B", "1990", "4"}, {"C", "NULL", "NULL"}})
	})

	t.Run("refusals", func(t *testing.T) {
		for q, want := range map[*Query]string{
			{Measures: []string{"ei.co2:yoy", "ei.co2:cagr(1990,1994)"}, Dimensions: byEntityYear}: "ask for them in two queries",
			{Measures: []string{"ei.co2:yoy"}, Dimensions: []string{"ei.entity"}}:                  "add ei.year to the dimensions",
			{Measures: []string{"ei.ci"}, Dimensions: []string{"ei.year"}}:                         "'ei.ci' isn't additive",
		} {
			if _, err := e.cubes.Compile(e.ctx, e.access, *q); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%v: want %q, got %v", q.Measures, want, err)
			}
		}
	})

	t.Run("pre-aggregation serves stage 1", func(t *testing.T) {
		q := Query{Measures: []string{"ei.co2:yoy", "ei.co2"}, Dimensions: byEntityYear}
		got, c := e.cubeRows(t, q)
		if c.PreAggregation != "ei.by_year" {
			t.Fatalf("not served from the pre-aggregation:\n%s", c.SQL)
		}
		raw, err := Compile(Schema{"ei": mustParse(t, itPanel)}, q, Options{})
		if err != nil {
			t.Fatal(err)
		}
		sameRows(t, "rollup vs raw", got, e.rows(t, raw.SQL, raw.Params))
	})
}

func mustParse(t *testing.T, src string) *Model {
	t.Helper()
	m, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	return &m
}

// The Go slug and its SQL twin agree on awkward values.
func TestSlugMatchesSQL(t *testing.T) {
	e := setup(t)
	values := []string{"Wind generation", "CO2 from Energy", "  2nd -- tier!! ", "Électricité", "a__b", "___", "Solar (PV) — TWh"}
	var lits []string
	for _, v := range values {
		lits = append(lits, "("+strings.ReplaceAll("'"+strings.ReplaceAll(v, "'", "''")+"'", "\n", "")+")")
	}
	got := e.rows(t, "SELECT "+slugSQL("v")+" FROM (VALUES "+strings.Join(lits, ", ")+") t(v)", nil)
	for i, v := range values {
		if got[i][0] != Slug(v) {
			t.Errorf("%q: SQL %q, Go %q", v, got[i][0], Slug(v))
		}
	}
}
