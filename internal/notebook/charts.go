package notebook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
)

// Charts are checked against the plotted query's result when set up by the CLI or the assistant. The
// UI saves half-configured charts while the user picks and falls back to default columns for unknown
// names; an agent gets an error naming the real columns instead.

// chartTypes are the chart types the web app draws.
func chartTypes() []string {
	return []string{"bar", "line", "area", "scatter", "pie", "combo", "histogram", "heatmap", "kpi"}
}

// ChartTypesHelp says what x and y mean per type.
const ChartTypesHelp = "bar, line, area, scatter, pie, combo (first y as bars, the rest as lines on a second axis), " +
	"histogram (bins y[0]), heatmap (x by y[0], coloured by numeric y[1]) or kpi (one number: y[0] of the first " +
	"row, or of the latest row when x is a date)"

// ChartSpec is a checked chart: type, x column and at least one y column, all in the result.
type ChartSpec struct {
	Type   string
	X      string
	Y      []string
	Labels ChartLabels
	// Set in the web app only; carried through other changes.
	Annotations []ChartAnnotation
}

// ChartAnnotation marks a date on a chart whose x axis is a date. An event (a methodology change, a
// policy) is a dashed line with its label. A series break is a solid line where the data's definition
// changes: lines don't join across it.
type ChartAnnotation struct {
	// The date, as the x column shows it (2020-03-01, 2022).
	X     string
	Label string
	// event or break.
	Kind string
}

// AnnotationsOf are a chart config's annotations; malformed entries are skipped.
func AnnotationsOf(config map[string]any) []ChartAnnotation {
	list, _ := config["annotations"].([]any)
	var out []ChartAnnotation
	for _, v := range list {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		a := ChartAnnotation{Kind: "event"}
		a.X, _ = m["x"].(string)
		a.Label, _ = m["label"].(string)
		if k, _ := m["kind"].(string); k == "break" {
			a.Kind = k
		}
		if strings.TrimSpace(a.X) != "" {
			out = append(out, a)
		}
	}
	return out
}

// ChartLabels are what a chart shows in place of column names: axis titles, and names for value
// columns (legend, tooltip, KPI caption). Empty means the column name. The chart's title is its
// cell's name.
type ChartLabels struct {
	X, Y string
	// Series names value columns, by column.
	Series map[string]string
}

// LabelsPatch changes labels: unset X and Y stay, empty ones clear; a Series entry replaces that
// column's name, or removes it when empty.
type LabelsPatch struct {
	X, Y   null.String
	Series map[string]string
}

// IsZero reports whether the patch changes nothing.
func (p LabelsPatch) IsZero() bool {
	return !p.X.Valid && !p.Y.Valid && len(p.Series) == 0
}

// WithLabels is the spec with current labels changed by patch. Patched series must be plotted
// values; current ones for columns no longer plotted are dropped, so changing y doesn't fail on them.
func (c ChartSpec) WithLabels(current ChartLabels, patch LabelsPatch) (ChartSpec, error) {
	l := ChartLabels{X: current.X, Y: current.Y, Series: map[string]string{}}
	if patch.X.Valid {
		l.X = patch.X.String
	}
	if patch.Y.Valid {
		l.Y = patch.Y.String
	}
	for col, name := range current.Series {
		l.Series[col] = name
	}
	for _, col := range slices.Sorted(maps.Keys(patch.Series)) {
		if !slices.Contains(c.Y, col) {
			return ChartSpec{}, apperr.Invalid("Can't label %s: it isn't a plotted value; the values are %s", col, strings.Join(c.Y, ", "))
		}
		l.Series[col] = patch.Series[col]
	}
	l.X, l.Y = strings.TrimSpace(l.X), strings.TrimSpace(l.Y)
	for col, name := range l.Series {
		if name = strings.TrimSpace(name); name == "" || !slices.Contains(c.Y, col) {
			delete(l.Series, col)
		} else {
			l.Series[col] = name
		}
	}
	c.Labels = l
	return c, nil
}

// LabelsOf are a chart config's labels.
func LabelsOf(config map[string]any) ChartLabels {
	l := ChartLabels{}
	l.X, _ = config["xLabel"].(string)
	l.Y, _ = config["yLabel"].(string)
	if m, ok := config["labels"].(map[string]any); ok {
		l.Series = map[string]string{}
		for col, v := range m {
			if s, ok := v.(string); ok {
				l.Series[col] = s
			}
		}
	}
	return l
}

// Config is the spec in the shape the web app reads. Unset labels are left out, so a chart without
// them reads back as it was saved.
func (c ChartSpec) Config(sourceCellID int64) map[string]any {
	y := make([]any, len(c.Y))
	for i, v := range c.Y {
		y[i] = v
	}
	out := map[string]any{"sourceCellId": float64(sourceCellID), "type": c.Type, "x": c.X, "y": y}
	if c.Labels.X != "" {
		out["xLabel"] = c.Labels.X
	}
	if c.Labels.Y != "" {
		out["yLabel"] = c.Labels.Y
	}
	if len(c.Labels.Series) > 0 {
		series := map[string]any{}
		for col, name := range c.Labels.Series {
			series[col] = name
		}
		out["labels"] = series
	}
	if len(c.Annotations) > 0 {
		list := make([]any, len(c.Annotations))
		for i, a := range c.Annotations {
			list[i] = map[string]any{"x": a.X, "label": a.Label, "kind": a.Kind}
		}
		out["annotations"] = list
	}
	return out
}

// Column is a result column.
type Column struct {
	Name string
	Type string
}

// Columns are a query's result columns: the query isn't run.
func Columns(ctx context.Context, queries *query.Service, access entities.WorkspaceAccess, label, sql string, params map[string]string) ([]Column, error) {
	described, err := queries.Describe(ctx, access, sql, params)
	if err != nil {
		var de *duck.Error
		if errors.As(err, &de) {
			return nil, apperr.Invalid("Can't read the columns of %s: %s", strings.ToLower(label), de.FirstLine())
		}
		return nil, err
	}
	cols := make([]Column, len(described))
	for i, c := range described {
		cols[i] = Column{Name: c.Name, Type: c.Type}
	}
	if len(cols) == 0 {
		return nil, apperr.Invalid("%s returns no columns", label)
	}
	return cols, nil
}

// ResolveChart checks type and columns against the result's columns and fills the defaults the UI
// would use: x the first column, y the first numeric column besides x. label names the SQL in
// messages ("Cell 12").
func ResolveChart(label string, cols []Column, chartType, x string, y []string) (ChartSpec, error) {
	t := strings.ToLower(strings.TrimSpace(chartType))
	if t == "" {
		t = "bar"
	}
	if types := chartTypes(); !slices.Contains(types, t) {
		return ChartSpec{}, apperr.Invalid("type must be one of %s", strings.Join(types, ", "))
	}
	if len(cols) == 0 {
		return ChartSpec{}, apperr.Invalid("%s returns no columns", label)
	}
	typeOf := map[string]string{}
	names := make([]string, len(cols))
	for i, c := range cols {
		typeOf[c.Name] = c.Type
		names[i] = c.Name
	}
	xCol := strings.TrimSpace(x)
	if xCol == "" {
		xCol = cols[0].Name
	}
	var yCols []string
	for _, c := range y {
		if c = strings.TrimSpace(c); c != "" {
			yCols = append(yCols, c)
		}
	}
	for _, c := range append([]string{xCol}, yCols...) {
		if _, ok := typeOf[c]; !ok {
			return ChartSpec{}, apperr.Invalid("%s has no column %s; its columns: %s", label, c, strings.Join(names, ", "))
		}
	}
	// Same defaults as the web app.
	if t == "heatmap" {
		if len(yCols) == 0 {
			for _, c := range cols {
				if c.Name != xCol {
					yCols = append(yCols, c.Name)
					break
				}
			}
		}
		if len(yCols) < 2 {
			for _, c := range cols {
				if c.Name != xCol && !slices.Contains(yCols, c.Name) && IsNumeric(c.Type) {
					yCols = append(yCols, c.Name)
					break
				}
			}
		}
		if len(yCols) != 2 || !IsNumeric(typeOf[yCols[1]]) {
			return ChartSpec{}, apperr.Invalid("A heatmap needs y = [row column, numeric value column]; %s has %s", label, strings.Join(names, ", "))
		}
		return ChartSpec{Type: t, X: xCol, Y: yCols}, nil
	}
	self := t == "kpi" || t == "histogram"
	if len(yCols) == 0 {
		for _, c := range cols {
			if (self || c.Name != xCol) && IsNumeric(c.Type) {
				yCols = append(yCols, c.Name)
				break
			}
		}
		if len(yCols) == 0 {
			besides := ""
			if !self {
				besides = " besides " + xCol
			}
			return ChartSpec{}, apperr.Invalid("%s has no numeric column%s; give y", label, besides)
		}
	}
	if self && !IsNumeric(typeOf[yCols[0]]) {
		return ChartSpec{}, apperr.Invalid("A %s needs a numeric value; %s is %s", t, yCols[0], typeOf[yCols[0]])
	}
	return ChartSpec{Type: t, X: xCol, Y: yCols}, nil
}

var numericType = regexp.MustCompile(`^(U?(TINYINT|SMALLINT|INTEGER|BIGINT|HUGEINT)|FLOAT|DOUBLE|DECIMAL(\(|$))`)

// IsNumeric is the web app's rule for numeric DuckDB types (lists and structs of numbers aren't).
func IsNumeric(duckType string) bool {
	return numericType.MatchString(strings.ToUpper(strings.TrimSpace(duckType))) && !strings.HasSuffix(duckType, "]")
}

// SourceOf is a chart config's source cell id, if one is picked.
func SourceOf(config map[string]any) null.Int {
	if n, ok := config["sourceCellId"].(float64); ok {
		return null.IntFrom(int64(n))
	}
	return null.Int{}
}

// DescribeChart is one line for agents: "bar of cell 12, x = region, y = amount".
func DescribeChart(config map[string]any) string {
	src := SourceOf(config)
	if !src.Valid {
		return "not set up (no source cell)"
	}
	t, _ := config["type"].(string)
	if t == "" {
		t = "bar"
	}
	x := "(default)"
	if v, ok := config["x"].(string); ok && v != "" {
		x = v
	}
	y := "(default)"
	if list, ok := config["y"].([]any); ok && len(list) > 0 {
		parts := make([]string, len(list))
		for i, v := range list {
			parts[i] = fmt.Sprint(v)
		}
		y = strings.Join(parts, ", ")
	}
	out := fmt.Sprintf("%s of cell %d, x = %s, y = %s", t, src.Int64, x, y)
	if l := LabelsOf(config); l.X != "" || l.Y != "" || len(l.Series) > 0 {
		out += ", labels: " + l.String()
	}
	if as := AnnotationsOf(config); len(as) > 0 {
		parts := make([]string, len(as))
		for i, a := range as {
			parts[i] = fmt.Sprintf("%s %q (%s)", a.X, a.Label, a.Kind)
		}
		out += ", annotations: " + strings.Join(parts, ", ")
	}
	return out
}

// String lists the labels set: `x "Month", y "USD", revenue "Revenue"`.
func (l ChartLabels) String() string {
	var parts []string
	if l.X != "" {
		parts = append(parts, fmt.Sprintf("x %q", l.X))
	}
	if l.Y != "" {
		parts = append(parts, fmt.Sprintf("y %q", l.Y))
	}
	for _, col := range slices.Sorted(maps.Keys(l.Series)) {
		parts = append(parts, fmt.Sprintf("%s %q", col, l.Series[col]))
	}
	return strings.Join(parts, ", ")
}

// normalizeJSON is v as encoding/json would read it back, so configs compare by value.
func normalizeJSON(v map[string]any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}
