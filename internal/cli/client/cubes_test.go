package client

import (
	"slices"
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/cube"
)

func TestParseFilter(t *testing.T) {
	cases := []struct {
		in, member, op string
		values         []string
	}{
		{"orders.status=paid,shipped", "orders.status", "equals", []string{"paid", "shipped"}},
		{"orders.status!=paid", "orders.status", "not_equals", []string{"paid"}},
		{"orders.revenue>=10", "orders.revenue", "gte", []string{"10"}},
		{"orders.revenue>10", "orders.revenue", "gt", []string{"10"}},
		{"orders.note~a=b", "orders.note", "contains", []string{"a=b"}},
		{"orders.code^=AB", "orders.code", "starts_with", []string{"AB"}},
		{"orders.status:set", "orders.status", "set", nil},
		{"orders.created_at:in_date_range:2026-01-01,2026-01-31", "orders.created_at", "in_date_range", []string{"2026-01-01", "2026-01-31"}},
	}
	for _, c := range cases {
		f, err := parseFilter(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if f.Member != c.member || f.Operator != c.op || !slices.Equal(f.Values, c.values) {
			t.Fatalf("%s: got %s %s %v", c.in, f.Member, f.Operator, f.Values)
		}
	}
	if _, err := parseFilter("orders.status"); err == nil {
		t.Fatal("no operator accepted")
	}
}

func TestParseTimeDim(t *testing.T) {
	td, err := parseTimeDim("orders.created_at:day:2026-01-01..2026-01-31")
	if err != nil || td.Granularity != "day" || !slices.Equal(td.DateRange, []string{"2026-01-01", "2026-01-31"}) {
		t.Fatalf("%v %v", td, err)
	}
	if _, err := parseTimeDim("orders.created_at"); err == nil {
		t.Fatal("bare member accepted")
	}
}

func TestParseOrderKeepsModifiers(t *testing.T) {
	for in, want := range map[string]struct {
		member string
		desc   bool
	}{
		"orders.revenue":               {"orders.revenue", false},
		"orders.revenue:desc":          {"orders.revenue", true},
		"ei.co2:yoy":                   {"ei.co2:yoy", false},
		"ei.co2:yoy:desc":              {"ei.co2:yoy", true},
		"ei.co2:cagr(2015,2025):asc":   {"ei.co2:cagr(2015,2025)", false},
		"orders.created_at.month:desc": {"orders.created_at.month", true},
	} {
		m, d := parseOrder(in)
		if m != want.member || d != want.desc {
			t.Errorf("%s: got %s %v", in, m, d)
		}
	}
}

func TestPanelScaffoldYAML(t *testing.T) {
	var sb strings.Builder
	err := writePanelYAML(&sb, "ei", "ei_series", map[string]string{"entity": "country", "time": "year", "measure": "sheet", "value": "value", "unit": "unit"},
		[]panelValue{{from: "CO2 from Energy", unit: "Mt"}, {from: "CO2: from energy"}, {from: "Year"}, {from: "2nd tier"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `name: ei
sql_table: "ei_series"
panel:
  entity: "country"
  time: "year"
  measure: "sheet"
  value: "value"
  unit: "unit"
  # Set additive: false on intensities and shares: they are never summed over entities.
  measures:
    co2_from_energy: { from: "CO2 from Energy", unit: "Mt" }
    co2_from_energy_2: { from: "CO2: from energy" }
    year_measure: { from: "Year" }
    _2nd_tier: { from: "2nd tier" }
`
	if sb.String() != want {
		t.Fatalf("got\n%s", sb.String())
	}
	m, err := cube.Parse(sb.String())
	if err != nil {
		t.Fatal(err)
	}
	if ps := cube.Check(m, cube.Schema{}); len(ps) > 0 {
		t.Fatal(ps)
	}
	for _, v := range []string{"Wind generation", "  2nd -- tier!! ", "Électricité"} {
		if measureSlug(v) != cube.Slug(v) {
			t.Errorf("%q: %q vs the server's %q", v, measureSlug(v), cube.Slug(v))
		}
	}
}
