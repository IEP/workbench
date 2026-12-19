package cube

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/IEP/workbench/internal/duck"
)

// Column is a compiled query's output column.
type Column struct {
	// The column's name in the result: cube.member, or cube.member.granularity.
	Key   string
	Title string
	// string, number, time or boolean.
	Type   string
	Format string
	// dimension, time or measure.
	Kind string
	// A panel measure's unit, if known.
	Unit string
}

// The column kinds.
const (
	KindDimension = "dimension"
	KindTime      = "time"
	KindMeasure   = "measure"
)

// RollupState says whether a pre-aggregation's table can serve queries: built, from the SQL the cube's
// current YAML generates.
type RollupState struct {
	Ready       bool
	RefreshedAt time.Time
}

// Options tune compilation.
type Options struct {
	// Pre-aggregation tables by name (RollupTable); one missing or not ready is never used.
	Rollups map[string]RollupState
}

// Compiled is a query as SQL. Filter values are in Params, read by {name:Type} placeholders in SQL,
// never spliced into it.
type Compiled struct {
	SQL     string
	Params  map[string]string
	Columns []Column
	// The pre-aggregation serving it (cube.name), if any, and when its table was last built.
	PreAggregation string
	RefreshedAt    time.Time
	// What the reader should know about how the result was computed (the double-counting guard).
	Notes []string
}

// maxQueryParams stays within the query service's limit on parameters.
const maxQueryParams = 50

// paramPrefix marks a compiled query's parameters, so they never collide with a notebook's.
const paramPrefix = "cube__p"

// selected is a member the query uses, resolved.
type selected struct {
	key   string // output column (or member, for filters)
	cube  string
	name  string
	kind  string // dimension, time, measure, segment
	typ   string // the dimension's type; measures: number
	gran  string
	title string
	fmt   string
	unit  string
}

// plan is a query resolved against the schema.
type plan struct {
	schema   Schema
	root     string
	dims     []selected // dimensions and time dimensions with a granularity, in query order
	measures []selected
	// Measures with modifiers (stage 2 or 3), and every output measure (plain or modified) in query order.
	mods     []modifier
	outputs  []string
	filters  []resolvedFilter
	ranges   []resolvedRange
	segments []selected
	order    []Order
	limit    int64
	// Registry panels whose rows are kept to countries (guard), and the notes saying so.
	guarded map[string]bool
	notes   []string
}

type resolvedFilter struct {
	member selected
	op     string
	values []string
}

type resolvedRange struct {
	member   selected
	from, to string
}

// Compile turns q into one SELECT over schema's cubes, served from a pre-aggregation when one in
// opts.Rollups covers it.
func Compile(schema Schema, q Query, opts Options) (Compiled, error) {
	p, err := resolve(schema, q)
	if err != nil {
		return Compiled{}, err
	}
	if len(p.mods) > 0 {
		return p.compileModifiers(opts)
	}
	if err := p.checkEntities(); err != nil {
		return Compiled{}, err
	}
	return p.stage(opts, &sqlBuilder{})
}

// stage is the plan as one SELECT, served from a pre-aggregation when one in opts covers it.
func (p *plan) stage(opts Options, b *sqlBuilder) (Compiled, error) {
	if rollup, state, ok := p.findRollup(opts); ok {
		// A rollup that turns out not to fit (a number measure using a dimension, say) falls back to the
		// cube's own tables: slower, never wrong.
		n, params := b.n, maps.Clone(b.params)
		if c, err := p.fromRollup(rollup, b); err == nil {
			c.PreAggregation = p.root + "." + rollup.Name
			c.RefreshedAt = state.RefreshedAt
			return c, nil
		}
		b.n, b.params = n, params
	}
	return p.raw(b)
}

// member resolves "cube.member".
func (s Schema) member(full string) (selected, error) {
	cube, name, ok := strings.Cut(full, ".")
	if !ok || cube == "" || name == "" {
		return selected{}, fmt.Errorf("'%s': write members as cube.member", full)
	}
	m, ok := s[cube]
	if !ok {
		return selected{}, fmt.Errorf("'%s': there is no cube named '%s'", full, cube)
	}
	if d, ok := m.dimension(name); ok {
		return selected{key: full, cube: cube, name: name, kind: KindDimension, typ: d.Type, title: TitleOr(d.Title, d.Name), fmt: d.Format}, nil
	}
	if sg, ok := m.segment(name); ok {
		return selected{key: full, cube: cube, name: name, kind: "segment", title: TitleOr(sg.Title, sg.Name)}, nil
	}
	if x, ok := m.lookupMeasure(name); ok {
		return selected{key: full, cube: cube, name: name, kind: KindMeasure, typ: TypeNumber, title: TitleOr(x.Title, x.Name), fmt: x.Format, unit: x.Unit}, nil
	}
	return selected{}, fmt.Errorf("'%s': cube '%s' has no member '%s'", full, cube, name)
}

func resolve(schema Schema, q Query) (*plan, error) {
	if q.Empty() {
		return nil, fmt.Errorf("pick at least one measure or dimension")
	}
	if q.Limit < 0 {
		return nil, fmt.Errorf("limit can't be negative")
	}
	p := &plan{schema: schema, limit: q.Limit}
	keys := map[string]bool{}
	for _, name := range q.Dimensions {
		s, err := schema.member(name)
		if err != nil {
			return nil, err
		}
		if s.kind != KindDimension {
			return nil, fmt.Errorf("'%s' is a %s, not a dimension", name, s.kind)
		}
		if !keys[s.key] {
			keys[s.key] = true
			p.dims = append(p.dims, s)
		}
	}
	for _, t := range q.TimeDimensions {
		s, err := schema.member(t.Dimension)
		if err != nil {
			return nil, err
		}
		if s.kind != KindDimension || s.typ != TypeTime {
			return nil, fmt.Errorf("'%s' isn't a time dimension", t.Dimension)
		}
		if t.Granularity != "" {
			if !slices.Contains(Granularities, t.Granularity) {
				return nil, fmt.Errorf("granularity '%s': use one of %s", t.Granularity, strings.Join(Granularities, ", "))
			}
			g := s
			g.kind, g.gran, g.key = KindTime, t.Granularity, TimeKey(s.key, t.Granularity)
			g.title = s.title + " (" + t.Granularity + ")"
			if !keys[g.key] {
				keys[g.key] = true
				p.dims = append(p.dims, g)
			}
		}
		if len(t.DateRange) > 0 {
			if len(t.DateRange) != 2 {
				return nil, fmt.Errorf("'%s': date_range is [from, to]", t.Dimension)
			}
			for _, v := range t.DateRange {
				if _, _, err := parseWhen(v); err != nil {
					return nil, fmt.Errorf("'%s': %w", t.Dimension, err)
				}
			}
			p.ranges = append(p.ranges, resolvedRange{member: s, from: t.DateRange[0], to: t.DateRange[1]})
		}
	}
	for _, name := range q.Measures {
		if HasModifier(name) {
			md, err := schema.resolveModifier(name)
			if err != nil {
				return nil, err
			}
			if !keys[md.key] {
				keys[md.key] = true
				p.mods = append(p.mods, md)
				p.outputs = append(p.outputs, md.key)
			}
			continue
		}
		s, err := schema.member(name)
		if err != nil {
			return nil, err
		}
		if s.kind != KindMeasure {
			return nil, fmt.Errorf("'%s' is a %s, not a measure", name, s.kind)
		}
		if !keys[s.key] {
			keys[s.key] = true
			p.measures = append(p.measures, s)
			p.outputs = append(p.outputs, s.key)
		}
	}
	// The measures modifiers read are computed in stage 1 too.
	for _, md := range p.mods {
		for _, m := range []selected{md.base, md.other} {
			if m.key != "" && !slices.ContainsFunc(p.measures, func(x selected) bool { return x.key == m.key }) {
				p.measures = append(p.measures, m)
			}
		}
	}
	for _, f := range q.Filters {
		if HasModifier(f.Member) {
			return nil, fmt.Errorf("can't filter on '%s': filter its measure, or order by it", f.Member)
		}
		s, err := schema.member(f.Member)
		if err != nil {
			return nil, err
		}
		if s.kind == "segment" {
			return nil, fmt.Errorf("'%s' is a segment: add it to segments, not filters", f.Member)
		}
		if err := checkFilter(s, f); err != nil {
			return nil, err
		}
		p.filters = append(p.filters, resolvedFilter{member: s, op: f.Operator, values: f.Values})
	}
	for _, name := range q.Segments {
		s, err := schema.member(name)
		if err != nil {
			return nil, err
		}
		if s.kind != "segment" {
			return nil, fmt.Errorf("'%s' is a %s, not a segment", name, s.kind)
		}
		p.segments = append(p.segments, s)
	}
	for _, o := range q.Order {
		o.Member = schema.canonicalMember(o.Member)
		if !keys[o.Member] {
			return nil, fmt.Errorf("can't order by '%s': only by a selected member (time dimensions: cube.member.granularity)", o.Member)
		}
		p.order = append(p.order, o)
	}
	if len(p.order) == 0 {
		p.order = defaultOrder(p)
	}
	root, err := p.pickRoot()
	if err != nil {
		return nil, err
	}
	p.root = root
	return p, nil
}

// defaultOrder: by the first time dimension, oldest first; with a panel's year, by the other dimensions
// then the year (a series per entity); else by the first measure, largest first.
func defaultOrder(p *plan) []Order {
	for _, d := range p.dims {
		if d.kind == KindTime {
			return []Order{{Member: d.key}}
		}
	}
	perEntity := len(p.mods) > 0 && p.mods[0].info.perEntity
	if i := slices.IndexFunc(p.dims, p.schema.isPanelYear); i >= 0 && !perEntity {
		var out []Order
		for _, d := range p.dims {
			if d.key != p.dims[i].key {
				out = append(out, Order{Member: d.key})
			}
		}
		return append(out, Order{Member: p.dims[i].key})
	}
	if len(p.outputs) > 0 {
		return []Order{{Member: p.outputs[0], Desc: true}}
	}
	return nil
}

func checkFilter(s selected, f Filter) error {
	if !slices.Contains(Operators, f.Operator) {
		return fmt.Errorf("filter on '%s': operator '%s' isn't one of %s", f.Member, f.Operator, strings.Join(Operators, ", "))
	}
	n := len(f.Values)
	switch f.Operator {
	case OpSet, OpNotSet:
		if n != 0 {
			return fmt.Errorf("filter on '%s': %s takes no values", f.Member, f.Operator)
		}
	case OpGt, OpGte, OpLt, OpLte, OpBeforeDate, OpAfterDate:
		if n != 1 {
			return fmt.Errorf("filter on '%s': %s takes one value", f.Member, f.Operator)
		}
	case OpInDateRange:
		if n != 2 {
			return fmt.Errorf("filter on '%s': in_date_range takes two values (from, to)", f.Member)
		}
	default:
		if n == 0 {
			return fmt.Errorf("filter on '%s': %s needs a value", f.Member, f.Operator)
		}
	}
	switch f.Operator {
	case OpInDateRange, OpBeforeDate, OpAfterDate:
		if s.typ != TypeTime {
			return fmt.Errorf("filter on '%s': %s is for time dimensions", f.Member, f.Operator)
		}
		for _, v := range f.Values {
			if _, _, err := parseWhen(v); err != nil {
				return fmt.Errorf("filter on '%s': %w", f.Member, err)
			}
		}
	case OpContains, OpNotContains, OpStartsWith:
		if s.kind == KindMeasure {
			return fmt.Errorf("filter on '%s': %s is for dimensions", f.Member, f.Operator)
		}
	}
	return nil
}

// whenLayouts are the date and timestamp forms filters accept.
var whenLayouts = []string{"2006-01-02", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", time.RFC3339}

// parseWhen reads a date or timestamp; dateOnly is true for a plain date.
func parseWhen(v string) (t time.Time, dateOnly bool, err error) {
	v = strings.TrimSpace(v)
	for i, l := range whenLayouts {
		if t, err := time.Parse(l, v); err == nil {
			return t, i == 0, nil
		}
	}
	return time.Time{}, false, fmt.Errorf("'%s' isn't a date (2026-01-31) or timestamp (2026-01-31 12:00:00)", v)
}

// pickRoot is the cube the query starts from: the one owning its measures (measures of the cubes it
// joins would be repeated once per row of it), or, without measures, one that reaches every other cube
// it uses.
func (p *plan) pickRoot() (string, error) {
	used := p.cubes()
	if len(p.measures) > 0 {
		root := p.measures[0].cube
		if _, err := joinPath(p.schema, root, used); err != nil {
			return "", err
		}
		// Every measure's own aggregates must be over root's rows, or rows that match them one to one.
		for _, m := range p.measures {
			for _, base := range p.schema.measureRefs(m.cube, m.name, map[string]bool{}) {
				cube, _, _ := strings.Cut(base, ".")
				if cube == root {
					continue
				}
				edges, err := joinPath(p.schema, root, []string{cube})
				if err != nil {
					return "", fmt.Errorf("measures of '%s' and '%s' can't be combined: %w", root, cube, err)
				}
				for _, e := range edges {
					if e.join.Relationship != OneToOne {
						return "", fmt.Errorf("measures of '%s' and '%s' can't be combined: '%s' is on the one side of a many_to_one join, so its values would be counted once per '%s' row; query them separately", root, cube, e.to, e.from)
					}
				}
			}
		}
		return root, nil
	}
	var firstErr error
	for _, c := range used {
		if _, err := joinPath(p.schema, c, used); err == nil {
			return c, nil
		} else if firstErr == nil {
			firstErr = err
		}
	}
	return "", firstErr
}

// cubes are the cubes the query's members belong to, in order.
func (p *plan) cubes() []string {
	var out []string
	add := func(c string) {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	for _, m := range p.measures {
		add(m.cube)
	}
	for _, d := range p.dims {
		add(d.cube)
	}
	for _, f := range p.filters {
		add(f.member.cube)
	}
	for _, r := range p.ranges {
		add(r.member.cube)
	}
	for _, s := range p.segments {
		add(s.cube)
	}
	return out
}

// edge is one join on the path from the root cube.
type edge struct {
	from, to string
	join     Join
}

// joinPath is the joins that connect root to every target, parents first. Joins are followed from the
// cube that declares them (its many side) to the cube it names. No path, or two equally short ones (an
// ambiguous query), is an error.
func joinPath(s Schema, root string, targets []string) ([]edge, error) {
	type info struct {
		dist, paths int
		via         edge
	}
	seen := map[string]*info{root: {paths: 1}}
	queue := []string{root}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		m := s[c]
		if m == nil {
			continue
		}
		for _, j := range m.Joins {
			if s[j.Name] == nil {
				continue
			}
			cur := seen[c]
			if n, ok := seen[j.Name]; ok {
				if n.dist == cur.dist+1 {
					n.paths += cur.paths
				}
				continue
			}
			seen[j.Name] = &info{dist: cur.dist + 1, paths: cur.paths, via: edge{from: c, to: j.Name, join: j}}
			queue = append(queue, j.Name)
		}
	}
	var out []edge
	added := map[string]bool{}
	for _, t := range targets {
		if t == root {
			continue
		}
		n, ok := seen[t]
		if !ok {
			return nil, fmt.Errorf("cube '%s' has no join path to '%s' (joins go from the many side: declare the join on '%s' or start from another cube)", root, t, root)
		}
		if n.paths > 1 {
			return nil, fmt.Errorf("'%s' can be reached from '%s' in more than one way; the query is ambiguous", t, root)
		}
		var path []edge
		for c := t; c != root; c = seen[c].via.from {
			path = append(path, seen[c].via)
		}
		slices.Reverse(path)
		for _, e := range path {
			if !added[e.to] {
				added[e.to] = true
				out = append(out, e)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b edge) int { return seen[a.to].dist - seen[b.to].dist })
	return out, nil
}

// sqlBuilder collects a statement's parts and its parameters.
type sqlBuilder struct {
	params map[string]string
	n      int
}

// param is a placeholder for value, as typ.
func (b *sqlBuilder) param(value, typ string) string {
	b.n++
	name := fmt.Sprintf("%s%d", paramPrefix, b.n)
	if b.params == nil {
		b.params = map[string]string{}
	}
	b.params[name] = value
	return "{" + name + ":" + typ + "}"
}

// paramType is the DuckDB type a filter value on a member of type typ is cast to.
func paramType(typ string) string {
	switch typ {
	case TypeNumber:
		return "DOUBLE"
	case TypeBoolean:
		return "BOOLEAN"
	case TypeTime:
		return "TIMESTAMP"
	}
	return "VARCHAR"
}

// condition is filter f on expression expr.
func (b *sqlBuilder) condition(expr string, f resolvedFilter) string {
	typ := paramType(f.member.typ)
	list := func() string {
		ps := make([]string, len(f.values))
		for i, v := range f.values {
			ps[i] = b.param(v, typ)
		}
		return strings.Join(ps, ", ")
	}
	text := "CAST(" + expr + " AS VARCHAR)"
	anyOf := func(fn string) string {
		cs := make([]string, len(f.values))
		for i, v := range f.values {
			if fn == "contains" {
				cs[i] = "contains(lower(" + text + "), lower(" + b.param(v, "VARCHAR") + "))"
			} else {
				cs[i] = "starts_with(" + text + ", " + b.param(v, "VARCHAR") + ")"
			}
		}
		return "(" + strings.Join(cs, " OR ") + ")"
	}
	switch f.op {
	case OpEquals:
		if len(f.values) == 1 {
			return expr + " = " + list()
		}
		return expr + " IN (" + list() + ")"
	case OpNotEquals:
		if len(f.values) == 1 {
			return "(" + expr + " <> " + list() + " OR " + expr + " IS NULL)"
		}
		return "(" + expr + " NOT IN (" + list() + ") OR " + expr + " IS NULL)"
	case OpContains:
		return anyOf("contains")
	case OpNotContains:
		return "(NOT " + anyOf("contains") + " OR " + expr + " IS NULL)"
	case OpStartsWith:
		return anyOf("starts_with")
	case OpGt:
		return expr + " > " + list()
	case OpGte:
		return expr + " >= " + list()
	case OpLt:
		return expr + " < " + list()
	case OpLte:
		return expr + " <= " + list()
	case OpSet:
		return expr + " IS NOT NULL"
	case OpNotSet:
		return expr + " IS NULL"
	case OpInDateRange:
		return b.dateRange(expr, f.values[0], f.values[1])
	case OpBeforeDate:
		return expr + " < " + b.param(f.values[0], "TIMESTAMP")
	case OpAfterDate:
		return b.after(expr, f.values[0])
	}
	return "TRUE"
}

// dateRange is from ≤ expr ≤ to, a plain date "to" counting its whole day.
func (b *sqlBuilder) dateRange(expr, from, to string) string {
	lower := expr + " >= " + b.param(strings.TrimSpace(from), "TIMESTAMP")
	return "(" + lower + " AND " + b.upTo(expr, to) + ")"
}

func (b *sqlBuilder) upTo(expr, to string) string {
	if _, dateOnly, _ := parseWhen(to); dateOnly {
		return expr + " < " + b.param(strings.TrimSpace(to), "DATE") + " + INTERVAL 1 DAY"
	}
	return expr + " <= " + b.param(strings.TrimSpace(to), "TIMESTAMP")
}

func (b *sqlBuilder) after(expr, v string) string {
	if _, dateOnly, _ := parseWhen(v); dateOnly {
		return expr + " >= " + b.param(strings.TrimSpace(v), "DATE") + " + INTERVAL 1 DAY"
	}
	return expr + " > " + b.param(strings.TrimSpace(v), "TIMESTAMP")
}

// truncate is expr at a granularity.
func truncate(gran, expr string) string { return "date_trunc(" + duck.String(gran) + ", " + expr + ")" }

// source is a cube's rows: its table or its SQL.
func source(m *Model) string {
	if strings.TrimSpace(m.SQLTable) != "" {
		return duck.Ident(m.SQLTable)
	}
	return duck.Subquery(m.SQL)
}

// statement assembles a SELECT.
type statement struct {
	selects       []string
	from          string
	where, having []string
	group         bool
	order         []string
	limit         int64
}

func (s statement) String() string {
	var sb strings.Builder
	sb.WriteString("SELECT\n  ")
	sb.WriteString(strings.Join(s.selects, ",\n  "))
	sb.WriteString("\nFROM ")
	sb.WriteString(s.from)
	if len(s.where) > 0 {
		sb.WriteString("\nWHERE ")
		sb.WriteString(strings.Join(s.where, "\n  AND "))
	}
	if s.group {
		sb.WriteString("\nGROUP BY ALL")
	}
	if len(s.having) > 0 {
		sb.WriteString("\nHAVING ")
		sb.WriteString(strings.Join(s.having, "\n  AND "))
	}
	if len(s.order) > 0 {
		sb.WriteString("\nORDER BY ")
		sb.WriteString(strings.Join(s.order, ", "))
	}
	if s.limit > 0 {
		fmt.Fprintf(&sb, "\nLIMIT %d", s.limit)
	}
	return sb.String()
}

// columns are the output columns, dimensions first.
func (p *plan) columns() []Column {
	var out []Column
	for _, d := range p.dims {
		out = append(out, Column{Key: d.key, Title: d.title, Type: d.typ, Format: d.fmt, Kind: d.kind})
	}
	for _, m := range p.measures {
		out = append(out, Column{Key: m.key, Title: m.title, Type: TypeNumber, Format: m.fmt, Kind: KindMeasure, Unit: m.unit})
	}
	return out
}

func (p *plan) orderBy() []string {
	out := make([]string, len(p.order))
	for i, o := range p.order {
		out[i] = duck.Ident(o.Member)
		if o.Desc {
			out[i] += " DESC NULLS LAST"
		} else {
			out[i] += " ASC NULLS LAST"
		}
	}
	return out
}

// from is root joined with every cube in used.
func (p *plan) from(e *expander, used []string) (string, error) {
	edges, err := joinPath(p.schema, p.root, used)
	if err != nil {
		return "", err
	}
	joined := map[string]bool{p.root: true}
	var sb strings.Builder
	root, err := p.source(p.root)
	if err != nil {
		return "", err
	}
	sb.WriteString(root + " AS " + Alias(p.root))
	for _, ed := range edges {
		before := len(e.used)
		on, err := e.render(ed.from, ed.join.SQL, rowLevel)
		if err != nil {
			return "", fmt.Errorf("join from '%s' to '%s': %w", ed.from, ed.to, err)
		}
		joined[ed.to] = true
		for _, c := range e.used[before:] {
			if !joined[c] {
				return "", fmt.Errorf("the join from '%s' to '%s' uses cube '%s', which isn't joined yet", ed.from, ed.to, c)
			}
		}
		src, err := p.source(ed.to)
		if err != nil {
			return "", err
		}
		sb.WriteString("\nLEFT JOIN " + src + " AS " + Alias(ed.to) + " ON " + on)
	}
	return sb.String(), nil
}

// raw is the query over the cubes' own tables.
func (p *plan) raw(b *sqlBuilder) (Compiled, error) {
	e := newExpander(p.schema)
	e.use(p.root)
	st := statement{limit: p.limit, order: p.orderBy()}
	for _, d := range p.dims {
		expr, err := e.Dimension(d.cube, d.name)
		if err != nil {
			return Compiled{}, err
		}
		if d.kind == KindTime {
			expr = truncate(d.gran, expr)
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
		if p.isGroupFilter(f) {
			cond, err := p.groupCondition(e, b, f)
			if err != nil {
				return Compiled{}, err
			}
			st.where = append(st.where, cond)
			continue
		}
		expr, err := e.Dimension(f.member.cube, f.member.name)
		if err != nil {
			return Compiled{}, err
		}
		st.where = append(st.where, b.condition(expr, f))
	}
	for _, r := range p.ranges {
		expr, err := e.Dimension(r.member.cube, r.member.name)
		if err != nil {
			return Compiled{}, err
		}
		st.where = append(st.where, b.dateRange(expr, r.from, r.to))
	}
	for _, s := range p.segments {
		expr, err := e.Segment(s.cube, s.name)
		if err != nil {
			return Compiled{}, err
		}
		st.where = append(st.where, expr)
	}
	from, err := p.from(e, slices.Clone(e.used))
	if err != nil {
		return Compiled{}, err
	}
	st.from = from
	st.where = append(st.where, p.guardConditions()...)
	st.group = len(p.dims) > 0
	if len(b.params) > maxQueryParams {
		return Compiled{}, fmt.Errorf("too many filter values (%d; at most %d)", len(b.params), maxQueryParams)
	}
	return Compiled{SQL: st.String(), Params: b.params, Columns: p.columns(), Notes: p.notes}, nil
}
