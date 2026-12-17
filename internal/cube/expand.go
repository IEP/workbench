package cube

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/IEP/workbench/internal/duck"
)

// Schema is the workspace's cubes by name: what a cube's joins and templates may refer to.
type Schema map[string]*Model

// refRe matches a template reference: {CUBE}, {member}, {cube} or {cube.member}. DuckDB struct literals
// ({'k': v}) never match: they have quotes and a colon.
var refRe = regexp.MustCompile(`\{\s*([A-Za-z_][A-Za-z0-9_]*)(?:\.([A-Za-z_][A-Za-z0-9_]*))?\s*}`)

// plainRe is a bare column name, which means {CUBE}.column.
var plainRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// level is where an expression is evaluated: per row (dimensions, segments, joins, inside aggregates)
// or per group (number measures, which combine other measures).
type level int

const (
	rowLevel level = iota
	groupLevel
)

// expander renders members' SQL, following references, and remembers every cube it touched (the query
// must join them).
type expander struct {
	schema Schema
	// The cubes referenced, in order of first use.
	used  []string
	stack []string
	// Set when serving from a pre-aggregation: base measures read its columns, and dimensions (which
	// aren't there) can't be used.
	rollup *rollupView
}

func newExpander(s Schema) *expander { return &expander{schema: s} }

// Alias is how a cube is named in generated SQL.
func Alias(cube string) string { return duck.Ident(cube) }

func (e *expander) use(cube string) {
	if !slices.Contains(e.used, cube) {
		e.used = append(e.used, cube)
	}
}

func (e *expander) model(cube string) (*Model, error) {
	m, ok := e.schema[cube]
	if !ok {
		return nil, fmt.Errorf("no cube named '%s'", cube)
	}
	return m, nil
}

// enter guards against a member that (through others) refers to itself.
func (e *expander) enter(key string) (func(), error) {
	if i := slices.Index(e.stack, key); i >= 0 {
		return nil, fmt.Errorf("{%s} refers to itself: %s", key, strings.Join(append(slices.Clone(e.stack[i:]), key), " → "))
	}
	e.stack = append(e.stack, key)
	return func() { e.stack = e.stack[:len(e.stack)-1] }, nil
}

// column is sql as a row-level column expression of cube: a bare name is qualified with the cube's alias.
func (e *expander) column(cube, sql string) (string, error) {
	s := strings.TrimSpace(sql)
	if plainRe.MatchString(s) && s != "CUBE" {
		e.use(cube)
		return Alias(cube) + "." + duck.Ident(s), nil
	}
	return e.render(cube, s, rowLevel)
}

// Dimension is a dimension's row-level SQL.
func (e *expander) Dimension(cube, name string) (string, error) {
	if e.rollup != nil {
		return "", fmt.Errorf("{%s.%s} isn't in the pre-aggregation", cube, name)
	}
	m, err := e.model(cube)
	if err != nil {
		return "", err
	}
	d, ok := m.dimension(name)
	if !ok {
		return "", fmt.Errorf("cube '%s' has no dimension '%s'", cube, name)
	}
	done, err := e.enter(cube + "." + name)
	if err != nil {
		return "", err
	}
	defer done()
	return e.column(cube, d.SQL)
}

// Measure is a measure's aggregate SQL (number measures: their formula over other measures).
func (e *expander) Measure(cube, name string) (string, error) {
	m, err := e.model(cube)
	if err != nil {
		return "", err
	}
	x, ok := m.lookupMeasure(name)
	if !ok {
		return "", fmt.Errorf("cube '%s' has no measure '%s'", cube, name)
	}
	done, err := e.enter(cube + "." + name)
	if err != nil {
		return "", err
	}
	defer done()
	e.use(cube)
	if x.Type == MeasureNumber {
		s, err := e.render(cube, x.SQL, groupLevel)
		return "(" + s + ")", err
	}
	if e.rollup != nil {
		return e.rollup.measure(cube+"."+name, x.Type)
	}
	if x.Type == MeasureCount && strings.TrimSpace(x.SQL) == "" {
		return "count(*)", nil
	}
	arg, err := e.column(cube, x.SQL)
	if err != nil {
		return "", err
	}
	if x.Panel.set() {
		cond, err := e.panelFilter(cube, x.Panel)
		if err != nil {
			return "", err
		}
		return aggregate(x.Type, arg) + " FILTER (WHERE " + cond + ")", nil
	}
	return aggregate(x.Type, arg), nil
}

// aggregate applies a measure type's aggregate to its argument.
func aggregate(typ, arg string) string {
	switch typ {
	case MeasureCountDistinct:
		return "count(DISTINCT " + arg + ")"
	case MeasureCount:
		return "count(" + arg + ")"
	}
	return typ + "(" + arg + ")"
}

// Segment is a segment's row-level condition.
func (e *expander) Segment(cube, name string) (string, error) {
	m, err := e.model(cube)
	if err != nil {
		return "", err
	}
	s, ok := m.segment(name)
	if !ok {
		return "", fmt.Errorf("cube '%s' has no segment '%s'", cube, name)
	}
	done, err := e.enter(cube + "." + name)
	if err != nil {
		return "", err
	}
	defer done()
	e.use(cube)
	out, err := e.render(cube, s.SQL, rowLevel)
	return "(" + out + ")", err
}

// render expands the references in sql, written in cube.
func (e *expander) render(cube, sql string, lv level) (string, error) {
	var firstErr error
	out := refRe.ReplaceAllStringFunc(sql, func(tok string) string {
		if firstErr != nil {
			return tok
		}
		m := refRe.FindStringSubmatch(tok)
		s, err := e.ref(cube, m[1], m[2], lv)
		if err != nil {
			firstErr = err
			return tok
		}
		return s
	})
	return out, firstErr
}

// ref resolves {a} or {a.b} written in cube.
func (e *expander) ref(cube, a, b string, lv level) (string, error) {
	if b == "" {
		if a == "CUBE" {
			e.use(cube)
			return Alias(cube), nil
		}
		if s, ok, err := e.member(cube, a, lv); ok || err != nil {
			return s, err
		}
		if _, ok := e.schema[a]; ok {
			e.use(a)
			return Alias(a), nil
		}
		if s, ok, err := e.slugMeasure(cube, a, lv); ok {
			return s, err
		}
		return "", fmt.Errorf("{%s} in cube '%s' is neither one of its members nor a cube", a, cube)
	}
	target := a
	if a == "CUBE" {
		target = cube
	}
	if _, ok := e.schema[target]; !ok {
		return "", fmt.Errorf("{%s.%s}: no cube named '%s'", a, b, a)
	}
	if s, ok, err := e.member(target, b, lv); ok || err != nil {
		return s, err
	}
	if s, ok, err := e.slugMeasure(target, b, lv); ok {
		return s, err
	}
	return "", fmt.Errorf("{%s.%s}: cube '%s' has no member '%s'", a, b, target, b)
}

// slugMeasure expands an unlisted panel measure (by its value's slug), if name is one.
func (e *expander) slugMeasure(cube, name string, lv level) (string, bool, error) {
	if _, ok := e.schema[cube].lookupMeasure(name); !ok {
		return "", false, nil
	}
	if lv != groupLevel {
		return "", true, fmt.Errorf("{%s} is a measure: only number measures may use other measures", name)
	}
	s, err := e.Measure(cube, name)
	return s, true, err
}

// member expands member name of cube, if there's one; ok is false when there's none.
func (e *expander) member(cube, name string, lv level) (string, bool, error) {
	m := e.schema[cube]
	if _, ok := m.dimension(name); ok {
		s, err := e.Dimension(cube, name)
		return "(" + s + ")", true, err
	}
	if _, ok := m.measure(name); ok {
		if lv != groupLevel {
			return "", true, fmt.Errorf("{%s} is a measure: only number measures may use other measures", name)
		}
		s, err := e.Measure(cube, name)
		return s, true, err
	}
	if _, ok := m.segment(name); ok {
		s, err := e.Segment(cube, name)
		return s, true, err
	}
	return "", false, nil
}

// measureRefs are the measures (cube.member) a number measure uses, directly or through other number
// measures; for any other measure, itself.
func (s Schema) measureRefs(cube, name string, seen map[string]bool) []string {
	key := cube + "." + name
	if seen[key] {
		return nil
	}
	seen[key] = true
	m, ok := s[cube]
	if !ok {
		return nil
	}
	x, ok := m.lookupMeasure(name)
	if !ok {
		return nil
	}
	if x.Type != MeasureNumber {
		return []string{key}
	}
	var out []string
	for _, r := range refRe.FindAllStringSubmatch(x.SQL, -1) {
		c, n := cube, r[1]
		if r[2] != "" {
			c, n = r[1], r[2]
			if c == "CUBE" {
				c = cube
			}
		}
		if mm, ok := s[c]; ok {
			if _, ok := mm.lookupMeasure(n); ok {
				out = append(out, s.measureRefs(c, n, seen)...)
			}
		}
	}
	return out
}
