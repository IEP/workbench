package notebook

import (
	"strings"
	"testing"
)

func TestIsNumericMatchesTheWebApp(t *testing.T) {
	for typ, want := range map[string]bool{
		"UBIGINT": true, "DECIMAL(18,2)": true, "FLOAT": true, "DOUBLE": true, "TINYINT": true, "HUGEINT": true,
		"VARCHAR": false, "DATE": false, "TIMESTAMP": false, "INTEGER[]": false, "INTERVAL": false, "DECIMALS": false,
	} {
		if IsNumeric(typ) != want {
			t.Errorf("IsNumeric(%s) != %v", typ, want)
		}
	}
}

func TestDescribeChart(t *testing.T) {
	if got := DescribeChart(map[string]any{}); got != "not set up (no source cell)" {
		t.Error(got)
	}
	spec := ChartSpec{Type: "line", X: "d", Y: []string{"a", "b"}}
	if got := DescribeChart(spec.Config(3)); got != "line of cell 3, x = d, y = a, b" {
		t.Error(got)
	}
}

func TestResolveChart(t *testing.T) {
	cols := []Column{{"region", "VARCHAR"}, {"day", "DATE"}, {"amount", "DECIMAL(18,2)"}, {"n", "UBIGINT"}}
	cases := []struct {
		typ, x string
		y      []string
		want   string // "type x y1,y2" or "!error substring"
	}{
		{"", "", nil, "bar region amount"},
		{"PIE", "region", []string{"n"}, "pie region n"},
		{"kpi", "day", nil, "kpi day amount"},
		{"histogram", "", []string{"region"}, "!needs a numeric value"},
		{"heatmap", "day", nil, "heatmap day region,amount"},
		{"bar", "nope", nil, "!has no column nope; its columns: region, day, amount, n"},
		{"donut", "", nil, "!type must be one of"},
	}
	for _, c := range cases {
		spec, err := ResolveChart("Cell 1", cols, c.typ, c.x, c.y)
		got := spec.Type + " " + spec.X + " " + strings.Join(spec.Y, ",")
		if err != nil {
			got = "!" + err.Error()
		}
		ok := got == c.want
		if strings.HasPrefix(c.want, "!") {
			ok = strings.Contains(got, c.want[1:])
		}
		if !ok {
			t.Errorf("%s/%s/%v: got %q want %q", c.typ, c.x, c.y, got, c.want)
		}
	}
}
