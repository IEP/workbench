package cube

import (
	"fmt"
	"slices"
	"time"

	"github.com/IEP/workbench/internal/duck"
)

// A pre-aggregation's table has one column per dimension (cube.member), one for its time dimension at
// its granularity (cube.member.granularity) and one per measure (cube.member), except avg measures,
// kept as their sum and count (cube.member__sum, cube.member__count) so they can be re-averaged.

const (
	avgSum   = "__sum"
	avgCount = "__count"
)

// rollupAlias names the pre-aggregation table in queries served from it.
const rollupAlias = `"r"`

// RollupSQL is the SELECT that builds pre-aggregation pa of cube.
func RollupSQL(s Schema, cube string, pa PreAggregation) (string, error) {
	m, ok := s[cube]
	if !ok {
		return "", fmt.Errorf("no cube named '%s'", cube)
	}
	p := &plan{schema: s, root: cube}
	e := newExpander(s)
	e.use(cube)
	st := statement{group: true}
	for _, name := range pa.Dimensions {
		c, d := splitMember(cube, name)
		expr, err := e.Dimension(c, d)
		if err != nil {
			return "", err
		}
		st.selects = append(st.selects, expr+" AS "+duck.Ident(c+"."+d))
		if sel, err := s.member(c + "." + d); err == nil {
			p.dims = append(p.dims, sel)
		}
	}
	if rollupGuarded(s, cube, p.dims) {
		p.guarded = map[string]bool{cube: true}
	}
	if pa.TimeDimension != "" {
		expr, err := e.Dimension(cube, pa.TimeDimension)
		if err != nil {
			return "", err
		}
		st.selects = append(st.selects, truncate(pa.Granularity, expr)+" AS "+duck.Ident(TimeKey(cube+"."+pa.TimeDimension, pa.Granularity)))
	}
	for _, name := range pa.Measures {
		x, ok := m.lookupMeasure(name)
		if !ok {
			return "", fmt.Errorf("cube '%s' has no measure '%s'", cube, name)
		}
		key := cube + "." + name
		if x.Type == MeasureAvg {
			arg, err := e.column(cube, x.SQL)
			if err != nil {
				return "", err
			}
			st.selects = append(st.selects, "sum("+arg+") AS "+duck.Ident(key+avgSum), "count("+arg+") AS "+duck.Ident(key+avgCount))
			continue
		}
		expr, err := e.Measure(cube, name)
		if err != nil {
			return "", err
		}
		st.selects = append(st.selects, expr+" AS "+duck.Ident(key))
	}
	if len(st.selects) == len(pa.Measures) && pa.TimeDimension == "" && len(pa.Dimensions) == 0 {
		st.group = false
	}
	from, err := p.from(e, slices.Clone(e.used))
	if err != nil {
		return "", err
	}
	st.from = from
	st.where = p.guardConditions()
	return st.String(), nil
}

// rollupView reads a pre-aggregation's columns.
type rollupView struct {
	measures map[string]bool
	// One rollup row per result group: any measure can be read as is.
	exact bool
}

func rollupCol(key string) string { return rollupAlias + "." + duck.Ident(key) }

// measure is how a base measure is re-aggregated from the pre-aggregation.
func (v *rollupView) measure(key, typ string) (string, error) {
	if !v.measures[key] {
		return "", fmt.Errorf("measure %s isn't in the pre-aggregation", key)
	}
	switch typ {
	case MeasureCount:
		return "coalesce(sum(" + rollupCol(key) + "), 0)", nil
	case MeasureSum:
		return "sum(" + rollupCol(key) + ")", nil
	case MeasureMin, MeasureMax:
		return typ + "(" + rollupCol(key) + ")", nil
	case MeasureAvg:
		return "(sum(" + rollupCol(key+avgSum) + ") / nullif(sum(" + rollupCol(key+avgCount) + "), 0))", nil
	case MeasureCountDistinct:
		if v.exact {
			return "sum(" + rollupCol(key) + ")", nil
		}
		return "", fmt.Errorf("measure %s (count_distinct) can only be read at the pre-aggregation's own grain", key)
	}
	return "", fmt.Errorf("measure %s can't be served from a pre-aggregation", key)
}

// derivable says whether a time dimension at granularity want can be computed from one at have.
func derivable(have, want string) bool {
	if have == want {
		return true
	}
	switch have {
	case "hour":
		return true
	case "day":
		return want != "hour"
	case "month":
		return want == "quarter" || want == "year"
	case "quarter":
		return want == "year"
	}
	return false
}

// truncTime is t at the start of its granularity (weeks start on Monday, as DuckDB's date_trunc).
func truncTime(t time.Time, g string) time.Time {
	y, mo, d := t.Date()
	switch g {
	case "hour":
		return t.Truncate(time.Hour)
	case "day":
		return time.Date(y, mo, d, 0, 0, 0, 0, t.Location())
	case "week":
		day := time.Date(y, mo, d, 0, 0, 0, 0, t.Location())
		return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	case "month":
		return time.Date(y, mo, 1, 0, 0, 0, 0, t.Location())
	case "quarter":
		return time.Date(y, ((mo-1)/3)*3+1, 1, 0, 0, 0, 0, t.Location())
	case "year":
		return time.Date(y, 1, 1, 0, 0, 0, 0, t.Location())
	}
	return t
}

// alignedStart: a bound that's the start of a granule (rows before it and from it fall in different
// granules).
func alignedStart(v, g string) bool {
	t, _, err := parseWhen(v)
	return err == nil && truncTime(t, g).Equal(t)
}

// alignedEnd: an inclusive end date whose next day starts a granule. Timestamps never are.
func alignedEnd(v, g string) bool {
	t, dateOnly, err := parseWhen(v)
	if err != nil || !dateOnly {
		return false
	}
	next := t.AddDate(0, 0, 1)
	return truncTime(next, g).Equal(next)
}

// findRollup is the first of the root cube's pre-aggregations that's ready and covers the query.
func (p *plan) findRollup(opts Options) (PreAggregation, RollupState, bool) {
	if len(opts.Rollups) == 0 || len(p.segments) > 0 {
		return PreAggregation{}, RollupState{}, false
	}
	for _, pa := range p.schema[p.root].PreAggregations {
		state, ok := opts.Rollups[RollupTable(p.root, pa.Name)]
		if ok && state.Ready && p.covers(pa) {
			return pa, state, true
		}
	}
	return PreAggregation{}, RollupState{}, false
}

// rollupDims are a pre-aggregation's dimensions as cube.member.
func rollupDims(root string, pa PreAggregation) map[string]bool {
	out := map[string]bool{}
	for _, d := range pa.Dimensions {
		c, n := splitMember(root, d)
		out[c+"."+n] = true
	}
	return out
}

// covers says whether pa can answer the query.
func (p *plan) covers(pa PreAggregation) bool {
	dims := rollupDims(p.root, pa)
	if !p.coversRegistry(dims) {
		return false
	}
	timeKey := ""
	if pa.TimeDimension != "" {
		timeKey = p.root + "." + pa.TimeDimension
	}
	plain, timed := 0, 0
	for _, d := range p.dims {
		switch {
		case d.kind == KindDimension && dims[d.key]:
			plain++
		case d.kind == KindTime && d.cube+"."+d.name == timeKey && derivable(pa.Granularity, d.gran):
			timed++
			if d.gran != pa.Granularity {
				timed++ // coarser than the rollup: not one row per group
			}
		default:
			return false
		}
	}
	exact := plain == len(dims) && ((timeKey == "" && timed == 0) || (timeKey != "" && timed == 1))
	measures := map[string]bool{}
	for _, name := range pa.Measures {
		measures[p.root+"."+name] = true
	}
	view := &rollupView{measures: measures, exact: exact}
	need := slices.Clone(p.measures)
	for _, f := range p.filters {
		if f.member.kind == KindMeasure {
			need = append(need, f.member)
		}
	}
	for _, m := range need {
		for _, base := range p.schema.measureRefs(m.cube, m.name, map[string]bool{}) {
			c, n := splitMember(m.cube, base)
			x, _ := p.schema[c].lookupMeasure(n)
			if _, err := view.measure(base, x.Type); err != nil {
				return false
			}
		}
	}
	for _, f := range p.filters {
		if f.member.kind == KindMeasure || dims[f.member.key] {
			continue
		}
		if f.member.key != timeKey {
			return false
		}
		switch f.op {
		case OpInDateRange:
			if !alignedStart(f.values[0], pa.Granularity) || !alignedEnd(f.values[1], pa.Granularity) {
				return false
			}
		case OpBeforeDate:
			if !alignedStart(f.values[0], pa.Granularity) {
				return false
			}
		case OpAfterDate:
			if !alignedEnd(f.values[0], pa.Granularity) {
				return false
			}
		case OpSet, OpNotSet:
		default:
			return false
		}
	}
	for _, r := range p.ranges {
		if r.member.key != timeKey || !alignedStart(r.from, pa.Granularity) || !alignedEnd(r.to, pa.Granularity) {
			return false
		}
	}
	return true
}

// fromRollup is the query over pre-aggregation pa's table (which covers it).
func (p *plan) fromRollup(pa PreAggregation, b *sqlBuilder) (Compiled, error) {
	dims := rollupDims(p.root, pa)
	timeCol := ""
	if pa.TimeDimension != "" {
		timeCol = rollupCol(TimeKey(p.root+"."+pa.TimeDimension, pa.Granularity))
	}
	plain, timed := 0, 0
	for _, d := range p.dims {
		if d.kind == KindTime {
			timed++
			if d.gran != pa.Granularity {
				timed++
			}
		} else {
			plain++
		}
	}
	measures := map[string]bool{}
	for _, name := range pa.Measures {
		measures[p.root+"."+name] = true
	}
	e := newExpander(p.schema)
	e.rollup = &rollupView{measures: measures, exact: plain == len(dims) && ((timeCol == "" && timed == 0) || (timeCol != "" && timed == 1))}
	st := statement{limit: p.limit, order: p.orderBy(), from: duck.Ident(RollupTable(p.root, pa.Name)) + " AS " + rollupAlias, group: len(p.dims) > 0}
	for _, d := range p.dims {
		expr := rollupCol(d.key)
		if d.kind == KindTime {
			expr = timeCol
			if d.gran != pa.Granularity {
				expr = truncate(d.gran, expr)
			}
		}
		st.selects = append(st.selects, expr+" AS "+duck.Ident(d.key))
	}
	for _, m := range p.measures {
		expr, err := e.Measure(m.cube, m.name)
		if err != nil {
			return Compiled{}, err
		}
		st.selects = append(st.selects, expr+" AS "+duck.Ident(m.key))
	}
	for _, f := range p.filters {
		if f.member.kind == KindMeasure {
			expr, err := e.Measure(f.member.cube, f.member.name)
			if err != nil {
				return Compiled{}, err
			}
			st.having = append(st.having, b.condition(expr, f))
			continue
		}
		col := rollupCol(f.member.key)
		if !dims[f.member.key] {
			col = timeCol
		}
		st.where = append(st.where, b.condition(col, f))
	}
	for _, r := range p.ranges {
		st.where = append(st.where, b.dateRange(timeCol, r.from, r.to))
	}
	if len(b.params) > maxQueryParams {
		return Compiled{}, fmt.Errorf("too many filter values (%d; at most %d)", len(b.params), maxQueryParams)
	}
	return Compiled{SQL: st.String(), Params: b.params, Columns: p.columns(), Notes: p.notes}, nil
}

// coversRegistry says whether a registry panel's pre-aggregation agrees with the query on the guard
// (both keep only countries, or neither does) and on groups (a rollup by group fans rows out, so only
// a query by group can read it).
func (p *plan) coversRegistry(dims map[string]bool) bool {
	if !p.schema[p.root].Panel.Registry() {
		return true
	}
	if dims[p.root+"."+PanelGroup] && !p.groups(p.root) {
		return false
	}
	var sel []selected
	for k := range dims {
		if m, err := p.schema.member(k); err == nil {
			sel = append(sel, m)
		}
	}
	return rollupGuarded(p.schema, p.root, sel) == p.guarded[p.root]
}
