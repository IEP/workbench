package cube

import (
	"strings"
	"testing"

	"github.com/guregu/null/v6"
)

const itRegistryPanel = `name: ei
sql_table: ei_series
panel:
  entity: country
  time: year
  measure: sheet
  value: value
  entities: registry
  measures:
    co2: { from: "CO2 from Energy", unit: Mt }
    ci:  { from: "Carbon intensity", additive: false }
pre_aggregations:
  - { name: by_year, measures: [co2], dimensions: [year] }
`

const itWorldBank = `name: wb
sql_table: wb_pop
panel:
  entity: country_name
  time: yr
  measure: indicator
  value: v
  entities: registry
`

const itKindColumn = `name: raw
sql_table: ei_series
panel:
  entity: country
  time: year
  measure: sheet
  value: value
  kind_column: entity_type
`

// seedRegistryPanel: EI spells Viet Nam and the UK its way, has a world total and a region the registry
// doesn't know; the World Bank spells Vietnam. GBR is in the EU for 2019, not 2020.
func seedRegistryPanel(t *testing.T, e env) {
	t.Helper()
	if _, err := e.registry.Seed(e.ctx, e.access); err != nil {
		t.Fatal(err)
	}
	e.sql(t,
		"CREATE TABLE ei_series (country VARCHAR, entity_type VARCHAR, year INTEGER, sheet VARCHAR, value DOUBLE)",
		`INSERT INTO ei_series VALUES
		  ('Viet Nam', 'country', 2019, 'CO2 from Energy', 10), ('Viet Nam', 'country', 2020, 'CO2 from Energy', 11),
		  ('Indonesia', 'country', 2019, 'CO2 from Energy', 20), ('Indonesia', 'country', 2020, 'CO2 from Energy', 22),
		  ('Germany', 'country', 2019, 'CO2 from Energy', 100), ('Germany', 'country', 2020, 'CO2 from Energy', 90),
		  ('France', 'country', 2019, 'CO2 from Energy', 50), ('France', 'country', 2020, 'CO2 from Energy', 45),
		  ('United Kingdom', 'country', 2019, 'CO2 from Energy', 40), ('United Kingdom', 'country', 2020, 'CO2 from Energy', 35),
		  ('Total World', 'total', 2019, 'CO2 from Energy', 1000), ('Total World', 'total', 2020, 'CO2 from Energy', 950),
		  ('Asia Pacific', 'region', 2019, 'CO2 from Energy', 500), ('Asia Pacific', 'region', 2020, 'CO2 from Energy', 520),
		  ('Germany', 'country', 2019, 'Carbon intensity', 60), ('France', 'country', 2019, 'Carbon intensity', 30)`,
		"CREATE TABLE wb_pop (country_name VARCHAR, yr INTEGER, indicator VARCHAR, v DOUBLE)",
		`INSERT INTO wb_pop VALUES ('Vietnam', 2019, 'Population', 96), ('Vietnam', 2020, 'Population', 97),
		  ('Indonesia', 2019, 'Population', 270), ('Indonesia', 2020, 'Population', 273)`,
	)
	for _, y := range []string{itRegistryPanel, itWorldBank, itKindColumn} {
		if _, err := e.cubes.Create(e.ctx, e.access, y); err != nil {
			t.Fatal(err)
		}
	}
	e.settle(t)
}

func TestRegistryPanel(t *testing.T) {
	e := setup(t)
	seedRegistryPanel(t, e)
	year := func(y string) Filter { return Filter{Member: "ei.year", Operator: OpEquals, Values: []string{y}} }
	if cols, err := e.cubes.RegistryColumns(e.ctx, e.access, "EI_SERIES"); err != nil || len(cols) != 1 || cols[0] != "country" {
		t.Fatalf("registry columns: %v %v", cols, err)
	}

	t.Run("aliases resolve to codes; unknown names stay", func(t *testing.T) {
		got, c := e.cubeRows(t, Query{
			Measures: []string{"ei.co2"}, Dimensions: []string{"ei.entity", "ei.entity_name", "ei.entity_kind"},
			Filters: []Filter{year("2020")}, Order: []Order{{Member: "ei.entity"}},
		})
		sameRows(t, "by entity", got, [][]string{
			{"Asia Pacific", "NULL", "NULL", "520"},
			{"DEU", "Germany", "country", "90"},
			{"FRA", "France", "country", "45"},
			{"GBR", "United Kingdom", "country", "35"},
			{"IDN", "Indonesia", "country", "22"},
			{"VNM", "Vietnam", "country", "11"},
			{"WLD", "World", "aggregate", "950"},
		})
		if len(c.Notes) != 0 {
			t.Fatalf("per-entity query has notes: %v", c.Notes)
		}
	})

	t.Run("two sources join on code and year", func(t *testing.T) {
		q := func(m, ent, yr string) Compiled {
			c, err := e.cubes.Compile(e.ctx, e.access, Query{Measures: []string{m}, Dimensions: []string{ent, yr}})
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		ei, wb := q("ei.co2", "ei.entity", "ei.year"), q("wb.population", "wb.entity", "wb.year")
		got := e.rows(t, "WITH a AS ("+ei.SQL+"), b AS ("+wb.SQL+`)
			SELECT a."ei.entity", a."ei.year", a."ei.co2" / b."wb.population" FROM a JOIN b ON a."ei.entity" = b."wb.entity" AND a."ei.year" = b."wb.year"
			ORDER BY 1, 2`, nil)
		sameRows(t, "per head", got, [][]string{
			{"IDN", "2019", "0.07407407407407407"},
			{"IDN", "2020", "0.08058608058608059"},
			{"VNM", "2019", "0.10416666666666667"},
			{"VNM", "2020", "0.1134020618556701"},
		})
	})

	t.Run("groups follow membership years", func(t *testing.T) {
		got, c := e.cubeRows(t, Query{
			Measures: []string{"ei.co2"}, Dimensions: []string{"ei.group", "ei.year"},
			Filters: []Filter{{Member: "ei.group", Operator: OpEquals, Values: []string{"eu"}}},
		})
		// 2019: DEU, FRA, GBR; 2020: GBR has left.
		sameRows(t, "eu", got, [][]string{{"eu", "2019", "190"}, {"eu", "2020", "135"}})
		if len(c.Notes) != 1 {
			t.Fatalf("notes: %v", c.Notes)
		}
		// The same filter without the group dimension is a semi-join: no fan-out.
		got, _ = e.cubeRows(t, Query{
			Measures: []string{"ei.co2"}, Dimensions: []string{"ei.year"},
			Filters: []Filter{{Member: "ei.group", Operator: OpEquals, Values: []string{"eu"}}},
		})
		sameRows(t, "eu without the dimension", got, [][]string{{"2019", "190"}, {"2020", "135"}})
	})

	t.Run("a country in two picked groups counts once", func(t *testing.T) {
		if _, err := e.registry.PutGroup(e.ctx, e.access, "g3", "Three"); err != nil {
			t.Fatal(err)
		}
		for _, c := range []string{"DEU", "FRA", "GBR"} {
			if err := e.registry.AddMember(e.ctx, e.access, "g3", c, null.Int{}, null.Int{}); err != nil {
				t.Fatal(err)
			}
		}
		got, _ := e.cubeRows(t, Query{
			Measures: []string{"ei.co2"}, Dimensions: []string{"ei.year"},
			Filters: []Filter{{Member: "ei.group", Operator: OpEquals, Values: []string{"eu", "g3"}}},
		})
		sameRows(t, "eu or g3", got, [][]string{{"2019", "190"}, {"2020", "170"}})
		got, _ = e.cubeRows(t, Query{
			Measures: []string{"ei.co2"}, Dimensions: []string{"ei.year"},
			Filters: []Filter{{Member: "ei.group", Operator: OpNotEquals, Values: []string{"eu"}}, year("2020")},
		})
		// Countries outside the EU in 2020: GBR, IDN, VNM (WLD and the unknown region aren't countries).
		sameRows(t, "not eu", got, [][]string{{"2020", "68"}})
	})

	t.Run("the guard keeps countries and says so", func(t *testing.T) {
		got, c := e.cubeRows(t, Query{Measures: []string{"ei.co2"}, Dimensions: []string{"ei.year"}})
		sameRows(t, "total", got, [][]string{{"2019", "220"}, {"2020", "203"}})
		if len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "countries only") {
			t.Fatalf("notes: %v", c.Notes)
		}
		if c.PreAggregation != "ei.by_year" {
			t.Fatalf("not served from the guarded pre-aggregation:\n%s", c.SQL)
		}
		raw, err := Compile(e.schema(t), Query{Measures: []string{"ei.co2"}, Dimensions: []string{"ei.year"}}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		sameRows(t, "rollup vs raw", got, e.rows(t, raw.SQL, raw.Params))

		// Picking kinds lifts it.
		got, c = e.cubeRows(t, Query{Measures: []string{"ei.co2"}, Dimensions: []string{"ei.entity_kind"}, Filters: []Filter{year("2020")}})
		sameRows(t, "by kind", got, [][]string{{"aggregate", "950"}, {"NULL", "520"}, {"country", "203"}})
		if len(c.Notes) != 0 || c.PreAggregation != "" {
			t.Fatalf("by kind: notes %v, pre-aggregation %q", c.Notes, c.PreAggregation)
		}
		// Modifiers carry the note from stage 1.
		_, c = e.cubeRows(t, Query{Measures: []string{"ei.co2:yoy"}, Dimensions: []string{"ei.year"}})
		if len(c.Notes) != 1 {
			t.Fatalf("modifier notes: %v", c.Notes)
		}
		// A non-additive measure over entities is still refused.
		if _, err := e.cubes.Compile(e.ctx, e.access, Query{Measures: []string{"ei.ci"}, Dimensions: []string{"ei.year"}}); err == nil || !strings.Contains(err.Error(), "isn't additive") {
			t.Fatalf("ci: %v", err)
		}
	})

	t.Run("a kind column without the registry refuses sums", func(t *testing.T) {
		_, err := e.cubes.Compile(e.ctx, e.access, Query{Measures: []string{"raw.co2_from_energy"}, Dimensions: []string{"raw.year"}})
		if err == nil || !strings.Contains(err.Error(), "would add up every entity_type") {
			t.Fatalf("want refusal, got %v", err)
		}
		got, _ := e.cubeRows(t, Query{
			Measures: []string{"raw.co2_from_energy"}, Dimensions: []string{"raw.year"},
			Filters: []Filter{{Member: "raw.entity_kind", Operator: OpEquals, Values: []string{"country"}}},
		})
		sameRows(t, "countries by hand", got, [][]string{{"2019", "220"}, {"2020", "203"}})
	})

	t.Run("a registry change reaches the next query", func(t *testing.T) {
		if _, err := e.registry.PutEntity(e.ctx, e.access, "apac", "Asia Pacific (EI)", "region"); err != nil {
			t.Fatal(err)
		}
		if err := e.registry.AddAlias(e.ctx, e.access, "APAC", "asia pacific", "ei_series"); err != nil {
			t.Fatal(err)
		}
		got, _ := e.cubeRows(t, Query{
			Measures: []string{"ei.co2"}, Dimensions: []string{"ei.entity", "ei.entity_kind"},
			Filters: []Filter{year("2020"), {Member: "ei.entity_kind", Operator: OpEquals, Values: []string{"region"}}},
		})
		sameRows(t, "apac", got, [][]string{{"APAC", "region", "520"}})
	})

	t.Run("viewers query registry panels", func(t *testing.T) {
		got, _ := e.run(t, e.viewer, Query{Measures: []string{"ei.co2"}, Dimensions: []string{"ei.year"}})
		if got != "2019\t220.0\n2020\t203.0" {
			t.Fatalf("viewer: %q", got)
		}
	})
}

// schema is the workspace's cubes, parsed.
func (e env) schema(t *testing.T) Schema {
	t.Helper()
	_, s, err := e.cubes.workspaceCubes(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
