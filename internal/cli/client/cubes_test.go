package client

import (
	"slices"
	"testing"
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
