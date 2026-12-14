package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
)

// MaxProfileRows is how many rows a profile reads at most, so a profile of a huge table stays quick.
const MaxProfileRows = 1_000_000

var (
	numericType = regexp.MustCompile(`^(U?(TINYINT|SMALLINT|INTEGER|BIGINT|HUGEINT)|FLOAT|DOUBLE|DECIMAL)\b`)
	floatType   = regexp.MustCompile(`^(FLOAT|DOUBLE)$`)
	// Lists, arrays, structs, maps, unions and JSON: no min, max or most common values.
	complexType = regexp.MustCompile(`^(STRUCT|MAP|UNION|JSON|VARIANT)\b|\[\d*\]$`)
)

// ColumnProfile is one column's statistics; what doesn't apply to its type is unset.
type ColumnProfile struct {
	Name     string
	Type     string
	Nulls    int64
	Distinct int64
	Min      null.String
	Max      null.String
	// Numbers only: 25th, 50th, 75th percentile; NaN where there's no value.
	Quartiles []float64
	// Most common values; nil for floats (every value is its own) and complex types.
	Top []ValueCount
}

// ValueCount is one of a column's most common values and how often it occurs (approximately).
type ValueCount struct {
	Value string
	Count int64
}

// Profile is a table's column statistics. Sampled: the table had more than MaxProfileRows rows.
type Profile struct {
	Rows    int64
	Sampled bool
	Columns []ColumnProfile
}

// Profiler computes column statistics for a table in one aggregate query: nulls, distinct values
// (approximate), min and max, quartiles of numbers and the most common values.
type Profiler struct {
	catalog *Catalog
	queries *query.Service
}

// NewProfiler profiles tables found through catalog, querying with the caller's role.
func NewProfiler(catalog *Catalog, queries *query.Service) *Profiler {
	return &Profiler{catalog: catalog, queries: queries}
}

// Profile reads the statistics of every column of table, from at most MaxProfileRows rows.
// Parameterized analyses (table macros) are refused: they have no rows without values.
func (p *Profiler) Profile(ctx context.Context, access entities.WorkspaceAccess, table string) (Profile, error) {
	t, err := p.catalog.Describe(ctx, access, table)
	if err != nil {
		return Profile{}, err
	}
	if t.Engine == EngineMacro {
		names := query.Names(t.Analysis.SQL)
		if len(names) == 0 {
			names = []string{"…"}
		}
		return Profile{}, apperr.Invalid("'%s' is a parameterized view (%s): profile a query that reads it with values instead",
			t.Name, strings.Join(names, ", "))
	}
	res, err := p.queries.RunSmall(ctx, access, profileSQL(t.Name, t.Columns), nil)
	if err != nil {
		return Profile{}, err
	}
	values, err := res.Values()
	if err != nil {
		return Profile{}, err
	}
	if len(values) != 1 || len(values[0]) != len(res.Columns) {
		return Profile{}, fmt.Errorf("unexpected profile output: %d rows", len(values))
	}
	row := make(map[string]any, len(res.Columns))
	for i, c := range res.Columns {
		row[c.Name] = values[0][i]
	}
	return parseProfile(row, t.Columns), nil
}

// profileSQL is the one aggregate query over a sample of at most MaxProfileRows+1 rows: for column i,
// n<i> nulls, d<i> distinct (approximate), lo<i>/hi<i> min and max, q<i> quartiles (numbers), t<i> the
// five most common values (not floats).
func profileSQL(table string, cols []Column) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "WITH sample AS MATERIALIZED (SELECT * FROM %s LIMIT %d)\nSELECT count(*) AS \"rows\"", duck.Ident(table), MaxProfileRows+1)
	for i, col := range cols {
		c := duck.Ident(col.Name)
		typ := strings.ToUpper(strings.TrimSpace(col.Type))
		fmt.Fprintf(&sb, ",\n  count(*) - count(%s) AS n%d, approx_count_distinct(%s) AS d%d", c, i, c, i)
		if complexType.MatchString(typ) {
			continue
		}
		fmt.Fprintf(&sb, ", CAST(min(%s) AS VARCHAR) AS lo%d, CAST(max(%s) AS VARCHAR) AS hi%d", c, i, c, i)
		if numericType.MatchString(typ) {
			fmt.Fprintf(&sb, ", quantile_cont(CAST(%s AS DOUBLE), [0.25, 0.5, 0.75]) AS q%d", c, i)
		}
		if !floatType.MatchString(typ) {
			// Struct keys quoted, so they're never read as {name:Type} placeholders.
			fmt.Fprintf(&sb, ", (SELECT list({'item': v, 'count': n} ORDER BY n DESC, v) FROM "+
				"(SELECT CAST(%s AS VARCHAR) AS v, count(*) AS n FROM sample WHERE %s IS NOT NULL GROUP BY ALL ORDER BY n DESC, v LIMIT 5)) AS t%d",
				c, c, i)
		}
	}
	sb.WriteString("\nFROM sample")
	return sb.String()
}

// parseProfile reads the profile query's one row, by column name.
func parseProfile(row map[string]any, cols []Column) Profile {
	rows := integer(row["rows"])
	p := Profile{Rows: min(rows, MaxProfileRows), Sampled: rows > MaxProfileRows, Columns: make([]ColumnProfile, len(cols))}
	for i, col := range cols {
		k := strconv.Itoa(i)
		cp := ColumnProfile{Name: col.Name, Type: col.Type, Nulls: integer(row["n"+k]), Distinct: integer(row["d"+k])}
		if v, ok := row["lo"+k].(string); ok {
			cp.Min = null.StringFrom(v)
		}
		if v, ok := row["hi"+k].(string); ok {
			cp.Max = null.StringFrom(v)
		}
		if q, ok := row["q"+k]; ok {
			// No values (all NULL, or no rows): NaN each.
			cp.Quartiles = []float64{math.NaN(), math.NaN(), math.NaN()}
			qs, _ := q.([]any)
			for j := 0; j < len(qs) && j < 3; j++ {
				if n, ok := qs[j].(json.Number); ok {
					if f, err := n.Float64(); err == nil {
						cp.Quartiles[j] = f
					}
				}
			}
		}
		if t, ok := row["t"+k]; ok {
			ts, _ := t.([]any)
			cp.Top = make([]ValueCount, 0, len(ts))
			for _, x := range ts {
				m, _ := x.(map[string]any)
				item, _ := m["item"].(string)
				cp.Top = append(cp.Top, ValueCount{Value: item, Count: integer(m["count"])})
			}
		}
		p.Columns[i] = cp
	}
	return p
}

// integer reads a JSON number, quoted or not.
func integer(v any) int64 {
	switch x := v.(type) {
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}
