package cube

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/IEP/workbench/internal/duck"
)

// A panel is a cube over a long table of entity × year × measure, one value per row. Its panel block
// derives the dimensions entity and year (a number: never date_trunc'd) and one measure per measure
// value, so a query names measures instead of pivoting with FILTER by hand; modifier.go adds the time
// operations (yoy, cagr, …) on top.

// Panel is a cube's panel block. Line is set when the block is present.
type Panel struct {
	// Columns (or expressions) of the cube's rows.
	Entity  string `yaml:"entity"`
	Time    string `yaml:"time"`
	Measure string `yaml:"measure"`
	Value   string `yaml:"value"`
	// The column holding each row's unit: scaffold reads it to fill each measure's unit.
	Unit string `yaml:"unit"`
	// "registry": entity names resolve through the workspace's entity registry (registry.go).
	Entities string `yaml:"entities"`
	// Without the registry: a column saying what each entity is (country, region, total). Summing
	// over entities is then refused unless the query picks a kind (registry.go).
	KindColumn string        `yaml:"kind_column"`
	Measures   PanelMeasures `yaml:"measures"`
	Line       int           `yaml:"-"`
}

// Defined reports whether the cube has a panel block.
func (p Panel) Defined() bool { return p.Line > 0 }

// PanelMeasure names one value of the measure column.
type PanelMeasure struct {
	Name        string `yaml:"-"`
	From        string `yaml:"from"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	Unit        string `yaml:"unit"`
	Format      string `yaml:"format"`
	// false: an intensity or share, never summed (max per group) nor combined over entities.
	Additive bool `yaml:"additive"`
	Line     int  `yaml:"-"`
}

// PanelMeasures are the listed measures, in YAML order (written as a mapping: name → fields).
type PanelMeasures []PanelMeasure

// UnmarshalYAML reads the mapping in order; additive is true unless set.
func (ms *PanelMeasures) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: panel measures are a mapping (co2: { from: \"CO2 from Energy\" })", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		var raw struct {
			From        string `yaml:"from"`
			Title       string `yaml:"title"`
			Description string `yaml:"description"`
			Unit        string `yaml:"unit"`
			Format      string `yaml:"format"`
			Additive    *bool  `yaml:"additive"`
		}
		if err := v.Decode(&raw); err != nil {
			return err
		}
		pm := PanelMeasure{
			Name: k.Value, From: raw.From, Title: raw.Title, Description: raw.Description, Unit: raw.Unit,
			Format: raw.Format, Additive: raw.Additive == nil || *raw.Additive, Line: k.Line,
		}
		*ms = append(*ms, pm)
	}
	return nil
}

// PanelSource says which rows a panel measure reads: those whose measure column is Value (or, with
// Slug, whose value's slug is Value).
type PanelSource struct {
	Value       string
	Slug        bool
	NonAdditive bool
}

func (s PanelSource) set() bool { return s.Value != "" }

// The panel's derived dimensions. EntityName and Group come with the registry, EntityKind with the
// registry or a kind column.
const (
	PanelEntity     = "entity"
	PanelYear       = "year"
	PanelEntityName = "entity_name"
	PanelEntityKind = "entity_kind"
	PanelGroup      = "group"
)

// derivePanel adds the members the panel block implies; Check reports what's wrong with the block.
func (m *Model) derivePanel() {
	p := m.Panel
	if !p.Defined() {
		return
	}
	entity := p.Entity
	if p.Registry() {
		entity = regCode
	}
	m.Dimensions = append(m.Dimensions,
		Dimension{Name: PanelEntity, Title: "Entity", SQL: entity, Type: TypeString, Line: p.Line, Derived: true},
		Dimension{Name: PanelYear, Title: "Year", SQL: p.Time, Type: TypeNumber, Line: p.Line, Derived: true},
	)
	switch {
	case p.Registry():
		m.Dimensions = append(m.Dimensions,
			Dimension{Name: PanelEntityName, Title: "Entity name", SQL: regName, Type: TypeString, Line: p.Line, Derived: true},
			Dimension{Name: PanelEntityKind, Title: "Entity kind", SQL: regKind, Type: TypeString, Line: p.Line, Derived: true},
			Dimension{Name: PanelGroup, Title: "Group", SQL: regGroup, Type: TypeString, Line: p.Line, Derived: true},
		)
	case strings.TrimSpace(p.KindColumn) != "":
		m.Dimensions = append(m.Dimensions,
			Dimension{Name: PanelEntityKind, Title: "Entity kind", SQL: p.KindColumn, Type: TypeString, Line: p.Line, Derived: true})
	}
	for _, pm := range p.Measures {
		m.Measures = append(m.Measures, panelMeasure(p, pm.Name, PanelSource{Value: pm.From, NonAdditive: !pm.Additive},
			TitleOr(pm.Title, pm.From), pm.Description, pm.Format, pm.Unit, pm.Line))
	}
}

func panelMeasure(p Panel, name string, src PanelSource, title, description, format, unit string, line int) Measure {
	typ := MeasureSum
	if src.NonAdditive {
		typ = MeasureMax
	}
	return Measure{
		Name: name, Title: title, Description: description, SQL: p.Value, Type: typ, Format: format, Unit: unit,
		Line: line, Panel: src,
	}
}

// lookupMeasure is the measure called name: one the cube defines, or on a panel, the unlisted measure
// value whose slug is name.
func (m *Model) lookupMeasure(name string) (Measure, bool) {
	if x, ok := m.measure(name); ok {
		return x, true
	}
	if !m.Panel.Defined() || name == "" || Slug(name) != name || len(name) > 63 || m.hasDimensionOrSegment(name) {
		return Measure{}, false
	}
	return panelMeasure(m.Panel, name, PanelSource{Value: name, Slug: true}, TitleOr("", name), "", "", "", 0), true
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Slug is a measure value as a member name: "Wind generation" → wind_generation, "2nd tier" → _2nd_tier.
// slugSQL computes the same in DuckDB.
func Slug(v string) string {
	s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(v), "_"), "_")
	if s != "" && s[0] >= '0' && s[0] <= '9' {
		s = "_" + s
	}
	return s
}

func slugSQL(expr string) string {
	return `regexp_replace(trim(regexp_replace(lower(` + expr + `), '[^a-z0-9]+', '_', 'g'), '_'), '^([0-9])', '_\1')`
}

// panelFilter is the row condition of a panel measure.
func (e *expander) panelFilter(cube string, src PanelSource) (string, error) {
	col, err := e.column(cube, e.schema[cube].Panel.Measure)
	if err != nil {
		return "", err
	}
	if src.Slug {
		col = slugSQL(col)
	}
	return col + " = " + duck.String(src.Value), nil
}

// checkPanel validates the panel block.
func checkPanel(m Model, add func(int, string, ...any)) {
	p := m.Panel
	if !p.Defined() {
		return
	}
	for _, f := range []struct{ key, value, what string }{
		{"entity", p.Entity, "the column naming the entity (country, region)"},
		{"time", p.Time, "the integer year column"},
		{"measure", p.Measure, "the column naming the measure"},
		{"value", p.Value, "the numeric value column"},
	} {
		if strings.TrimSpace(f.value) == "" {
			add(p.Line, "panel needs %s: %s", f.key, f.what)
		}
		checkNoPlaceholders(p.Line, "panel "+f.key, f.value, add)
	}
	switch p.Entities {
	case "", EntitiesRegistry:
	default:
		add(p.Line, "panel entities: '%s' isn't known (leave it out, or registry)", p.Entities)
	}
	checkNoPlaceholders(p.Line, "panel kind_column", p.KindColumn, add)
	from := map[string]string{}
	for _, pm := range p.Measures {
		if strings.TrimSpace(pm.From) == "" {
			add(pm.Line, "panel measure '%s' needs from: the value of the %s column it reads", pm.Name, p.Measure)
			continue
		}
		if prev, ok := from[pm.From]; ok {
			add(pm.Line, "panel measures '%s' and '%s' both read '%s'", prev, pm.Name, pm.From)
		}
		from[pm.From] = pm.Name
	}
}

// panelYear is the year dimension of a panel cube, as cube.year.
func panelYear(cube string) string { return cube + "." + PanelYear }

func panelEntity(cube string) string { return cube + "." + PanelEntity }

// isPanelYear reports whether s is a panel's derived year dimension.
func (s Schema) isPanelYear(sel selected) bool {
	m := s[sel.cube]
	return m != nil && m.Panel.Defined() && sel.kind == KindDimension && sel.name == PanelYear
}

// spansEntities reports whether a query plan combines several entities of panel cube into one row: it
// groups by neither the entity nor (registry) its name, and filters neither to one value.
func (p *plan) spansEntities(cube string) bool {
	keys := []string{panelEntity(cube), cube + "." + PanelEntityName}
	for _, d := range p.dims {
		if slices.Contains(keys, d.key) {
			return false
		}
	}
	for _, f := range p.filters {
		if slices.Contains(keys, f.member.key) && f.op == OpEquals && len(f.values) == 1 {
			return false
		}
	}
	return true
}

// NonAdditive reports whether measure name of model m reads a non-additive panel measure.
func NonAdditive(m *Model, name string) bool {
	s := Schema{m.Name: m}
	for _, base := range s.measureRefs(m.Name, name, map[string]bool{}) {
		c, n := splitMember(m.Name, base)
		if c != m.Name {
			continue
		}
		if x, ok := m.lookupMeasure(n); ok && x.Panel.NonAdditive {
			return true
		}
	}
	return false
}

// checkEntities guards a query against combining entities wrongly: a non-additive panel measure over
// several entities is refused, and an additive one keeps only countries (registry) or is refused
// (kind column) unless the query picks the kinds itself.
func (p *plan) checkEntities() error {
	need := append([]selected(nil), p.measures...)
	for _, f := range p.filters {
		if f.member.kind == KindMeasure {
			need = append(need, f.member)
		}
	}
	additive := map[string]string{} // panel cube → an additive measure it sums over several entities
	for _, m := range need {
		for _, base := range p.schema.measureRefs(m.cube, m.name, map[string]bool{}) {
			c, n := splitMember(m.cube, base)
			x, ok := p.schema[c].lookupMeasure(n)
			if !ok || !x.Panel.set() || !p.spansEntities(c) {
				continue
			}
			if x.Panel.NonAdditive {
				return fmt.Errorf("'%s' isn't additive (additive: false in the panel block), so it can't be combined over several entities: add %s as a dimension, or filter it to one entity", base, panelEntity(c))
			}
			if _, ok := additive[c]; !ok {
				additive[c] = base
			}
		}
	}
	for _, c := range slices.Sorted(maps.Keys(additive)) {
		if err := p.guard(c, additive[c]); err != nil {
			return err
		}
	}
	return nil
}
