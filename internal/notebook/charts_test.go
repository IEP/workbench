package notebook

import (
	"reflect"
	"strings"
	"testing"

	"github.com/guregu/null/v6"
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

func TestChartLabels(t *testing.T) {
	spec := ChartSpec{Type: "line", X: "day", Y: []string{"rev", "n"}}

	// A chart without labels saves no label keys, so it compares equal to one saved before labels.
	if cfg := spec.Config(3); len(cfg) != 4 {
		t.Errorf("unlabelled config has extra keys: %v", cfg)
	}

	set, err := spec.WithLabels(ChartLabels{}, LabelsPatch{
		X: null.StringFrom(" Day "), Y: null.StringFrom("USD"), Series: map[string]string{"rev": "Revenue", "n": "Orders"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Saved, then read back as the store returns it (JSON).
	saved := normalizeJSON(set.Config(3)).(map[string]any)
	want := ChartLabels{X: "Day", Y: "USD", Series: map[string]string{"rev": "Revenue", "n": "Orders"}}
	if got := LabelsOf(saved); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: got %+v want %+v", got, want)
	}
	if got := DescribeChart(saved); got != `line of cell 3, x = day, y = rev, n, labels: x "Day", y "USD", n "Orders", rev "Revenue"` {
		t.Error(got)
	}

	// An update that only changes y keeps the other labels and drops the one for the unplotted column.
	other := ChartSpec{Type: "line", X: "day", Y: []string{"rev"}}
	kept, err := other.WithLabels(LabelsOf(saved), LabelsPatch{})
	if err != nil {
		t.Fatal(err)
	}
	if want := (ChartLabels{X: "Day", Y: "USD", Series: map[string]string{"rev": "Revenue"}}); !reflect.DeepEqual(kept.Labels, want) {
		t.Errorf("kept: got %+v want %+v", kept.Labels, want)
	}

	// Empty values clear.
	cleared, err := spec.WithLabels(LabelsOf(saved), LabelsPatch{X: null.StringFrom(""), Series: map[string]string{"rev": ""}})
	if err != nil {
		t.Fatal(err)
	}
	if want := (ChartLabels{Y: "USD", Series: map[string]string{"n": "Orders"}}); !reflect.DeepEqual(cleared.Labels, want) {
		t.Errorf("cleared: got %+v want %+v", cleared.Labels, want)
	}

	// Naming a column that isn't plotted is an error that lists the plotted ones.
	if _, err := spec.WithLabels(ChartLabels{}, LabelsPatch{Series: map[string]string{"day": "Day"}}); err == nil ||
		!strings.Contains(err.Error(), "the values are rev, n") {
		t.Errorf("unplotted label: %v", err)
	}
}

// Annotations made in the app survive the round trip through a config, and are described for the CLI
// and the assistant. A chart without them saves no key; malformed entries are dropped.
func TestChartAnnotations(t *testing.T) {
	spec := ChartSpec{Type: "line", X: "year", Y: []string{"coal"}}
	if _, ok := spec.Config(3)["annotations"]; ok {
		t.Error("annotations key without annotations")
	}
	cfg := normalizeJSON(map[string]any{
		"sourceCellId": 3, "type": "line", "x": "year", "y": []any{"coal"},
		"annotations": []any{
			map[string]any{"x": "2020", "label": "COVID"},
			map[string]any{"x": "2022", "label": "New method", "kind": "break"},
			map[string]any{"x": " ", "label": "no date"},
			"junk",
		},
	}).(map[string]any)
	want := []ChartAnnotation{{X: "2020", Label: "COVID", Kind: "event"}, {X: "2022", Label: "New method", Kind: "break"}}
	got := AnnotationsOf(cfg)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	spec.Annotations = got
	if back := AnnotationsOf(normalizeJSON(spec.Config(3)).(map[string]any)); !reflect.DeepEqual(back, want) {
		t.Errorf("round trip: %+v", back)
	}
	if d := DescribeChart(cfg); d != `line of cell 3, x = year, y = coal, annotations: 2020 "COVID" (event), 2022 "New method" (break)` {
		t.Error(d)
	}
}
