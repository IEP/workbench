package notebook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	Type string
	X    string
	Y    []string
}

// Config is the spec in the shape the web app reads.
func (c ChartSpec) Config(sourceCellID int64) map[string]any {
	y := make([]any, len(c.Y))
	for i, v := range c.Y {
		y[i] = v
	}
	return map[string]any{"sourceCellId": float64(sourceCellID), "type": c.Type, "x": c.X, "y": y}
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
	return fmt.Sprintf("%s of cell %d, x = %s, y = %s", t, src.Int64, x, y)
}

// normalizeJSON is v as encoding/json would read it back, so configs compare by value.
func normalizeJSON(v map[string]any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}
