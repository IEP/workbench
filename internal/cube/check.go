package cube

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
)

// nameRe is what cube, member and pre-aggregation names look like.
var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

// RollupTable is the table a pre-aggregation is kept in: a table analysis the cube owns.
func RollupTable(cube, preAgg string) string { return cube + "__" + preAgg }

// Check validates m on its own and against schema (the workspace's other cubes, which its joins and
// references may name; m itself is added to it). Problems carry the YAML's lines.
func Check(m Model, schema Schema) Problems {
	var ps Problems
	add := func(line int, format string, args ...any) {
		ps = append(ps, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	switch {
	case m.Name == "":
		add(0, "name is required")
	case !nameRe.MatchString(m.Name) || m.Name == "CUBE":
		add(0, "name '%s': use letters, digits and _, starting with a letter or _", m.Name)
	case strings.EqualFold(m.Name, "new"):
		add(0, "'new' is reserved (the editor's address for a new cube): pick another name")
	}
	switch {
	case strings.TrimSpace(m.SQLTable) == "" && strings.TrimSpace(m.SQL) == "":
		add(0, "give the cube's data: sql_table (a workspace table) or sql (a SELECT)")
	case strings.TrimSpace(m.SQLTable) != "" && strings.TrimSpace(m.SQL) != "":
		add(0, "give sql_table or sql, not both")
	case m.SQLTable != "" && !duck.IsValidIdentifier(m.SQLTable):
		add(0, "sql_table '%s' isn't a table name", m.SQLTable)
	}
	checkNoPlaceholders(0, "sql", m.SQL, add)
	if checkPanel(m, add); len(ps) > 0 && m.Panel.Defined() {
		return ps // The derived members would only repeat the block's problems.
	}

	seen := map[string]int{}
	// Members the panel block derives come last; a written one of the same name is reported at its line.
	derived := map[string]bool{}
	for _, d := range m.Dimensions {
		derived[d.Name] = derived[d.Name] || d.Derived
	}
	for _, x := range m.Measures {
		derived[x.Name] = derived[x.Name] || x.Panel.set()
	}
	member := func(line int, kind, name string) {
		switch {
		case name == "":
			add(line, "a %s needs a name", kind)
		case !nameRe.MatchString(name) || name == "CUBE":
			add(line, "%s name '%s': use letters, digits and _, starting with a letter or _", kind, name)
		case seen[name] > 0 && derived[name]:
			add(seen[name], "'%s' is also derived from the panel block (line %d): rename this member", name, line)
		case seen[name] > 0:
			add(line, "'%s' is already defined on line %d: dimensions, measures and segments share one namespace", name, seen[name])
		default:
			seen[name] = max(line, 1)
		}
	}
	for _, d := range m.Dimensions {
		member(d.Line, "dimension", d.Name)
		if !slices.Contains(dimensionTypes, d.Type) {
			add(d.Line, "dimension '%s': type must be one of %s", d.Name, strings.Join(dimensionTypes, ", "))
		}
		if strings.TrimSpace(d.SQL) == "" {
			add(d.Line, "dimension '%s' needs sql (a column, or an expression)", d.Name)
		}
		checkNoPlaceholders(d.Line, "dimension '"+d.Name+"'", d.SQL, add)
	}
	for _, x := range m.Measures {
		member(x.Line, "measure", x.Name)
		if !slices.Contains(measureTypes, x.Type) {
			add(x.Line, "measure '%s': type must be one of %s", x.Name, strings.Join(measureTypes, ", "))
		}
		if strings.TrimSpace(x.SQL) == "" && x.Type != MeasureCount {
			add(x.Line, "measure '%s' needs sql", x.Name)
		}
		checkNoPlaceholders(x.Line, "measure '"+x.Name+"'", x.SQL, add)
	}
	for _, s := range m.Segments {
		member(s.Line, "segment", s.Name)
		if strings.TrimSpace(s.SQL) == "" {
			add(s.Line, "segment '%s' needs sql (a condition)", s.Name)
		}
		checkNoPlaceholders(s.Line, "segment '"+s.Name+"'", s.SQL, add)
	}

	full := Schema{}
	for k, v := range schema {
		full[k] = v
	}
	full[m.Name] = &m
	joined := map[string]bool{}
	for _, j := range m.Joins {
		switch {
		case j.Name == "":
			add(j.Line, "a join needs the name of the cube it joins")
		case j.Name == m.Name:
			add(j.Line, "a cube can't join itself")
		case full[j.Name] == nil:
			add(j.Line, "join '%s': there is no cube named '%s'", j.Name, j.Name)
		case joined[j.Name]:
			add(j.Line, "'%s' is joined twice", j.Name)
		}
		joined[j.Name] = true
		if !slices.Contains(relationships, j.Relationship) {
			add(j.Line, "join '%s': relationship must be many_to_one or one_to_one (a one_to_many join would repeat this cube's rows and inflate its measures; define the join on the other cube instead)", j.Name)
		}
		if strings.TrimSpace(j.SQL) == "" {
			add(j.Line, "join '%s' needs sql (the ON condition, e.g. {CUBE}.customer_id = {%s}.id)", j.Name, j.Name)
		}
		checkNoPlaceholders(j.Line, "join '"+j.Name+"'", j.SQL, add)
	}
	if len(ps) > 0 {
		return ps // References can't be followed reliably until the members themselves are sound.
	}

	// Every member must expand: references resolve, no loops, measures only where they may be.
	for _, d := range m.Dimensions {
		if _, err := newExpander(full).Dimension(m.Name, d.Name); err != nil {
			add(d.Line, "dimension '%s': %s", d.Name, err)
		}
	}
	for _, x := range m.Measures {
		if _, err := newExpander(full).Measure(m.Name, x.Name); err != nil {
			add(x.Line, "measure '%s': %s", x.Name, err)
		}
	}
	for _, s := range m.Segments {
		if _, err := newExpander(full).Segment(m.Name, s.Name); err != nil {
			add(s.Line, "segment '%s': %s", s.Name, err)
		}
	}
	for _, j := range m.Joins {
		if _, err := newExpander(full).render(m.Name, j.SQL, rowLevel); err != nil {
			add(j.Line, "join '%s': %s", j.Name, err)
		}
	}
	ps = append(ps, checkPreAggregations(m, full)...)
	return ps
}

func checkNoPlaceholders(line int, what, sql string, add func(int, string, ...any)) {
	if names := query.Names(sql); len(names) > 0 {
		add(line, "%s uses query parameters ({%s:…}); cubes can't have parameters: filter in the query instead", what, names[0])
	}
}

func checkPreAggregations(m Model, schema Schema) Problems {
	var ps Problems
	add := func(line int, format string, args ...any) {
		ps = append(ps, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	seen := map[string]bool{}
	for _, p := range m.PreAggregations {
		switch {
		case p.Name == "":
			add(p.Line, "a pre-aggregation needs a name")
			continue
		case !nameRe.MatchString(p.Name):
			add(p.Line, "pre-aggregation name '%s': use letters, digits and _", p.Name)
			continue
		case seen[p.Name]:
			add(p.Line, "pre-aggregation '%s' is defined twice", p.Name)
		case !duck.IsValidIdentifier(RollupTable(m.Name, p.Name)):
			add(p.Line, "pre-aggregation '%s': its table name %s is longer than 63 characters", p.Name, RollupTable(m.Name, p.Name))
		}
		seen[p.Name] = true
		if len(p.Measures) == 0 {
			add(p.Line, "pre-aggregation '%s' needs measures", p.Name)
		}
		for _, name := range p.Measures {
			x, ok := m.lookupMeasure(name)
			switch {
			case !ok:
				add(p.Line, "pre-aggregation '%s': '%s' isn't a measure of %s", p.Name, name, m.Name)
			case x.Type == MeasureNumber:
				add(p.Line, "pre-aggregation '%s': '%s' is a number measure; list the measures it uses instead (it is then served from them)", p.Name, name)
			case x.Panel.NonAdditive && !slices.Contains(p.Dimensions, PanelEntity) && !slices.Contains(p.Dimensions, panelEntity(m.Name)):
				add(p.Line, "pre-aggregation '%s': '%s' isn't additive, so it can't be rolled up over entities: add entity to its dimensions", p.Name, name)
			}
		}
		for _, name := range p.Dimensions {
			cube, dim := splitMember(m.Name, name)
			mm, ok := schema[cube]
			if !ok {
				add(p.Line, "pre-aggregation '%s': no cube named '%s'", p.Name, cube)
				continue
			}
			if _, ok := mm.dimension(dim); !ok {
				add(p.Line, "pre-aggregation '%s': '%s' isn't a dimension of %s", p.Name, dim, cube)
				continue
			}
			if cube != m.Name {
				if _, err := joinPath(schema, m.Name, []string{cube}); err != nil {
					add(p.Line, "pre-aggregation '%s': %s", p.Name, err)
				}
			}
		}
		if p.TimeDimension != "" {
			d, ok := m.dimension(p.TimeDimension)
			switch {
			case !ok:
				add(p.Line, "pre-aggregation '%s': '%s' isn't a dimension of %s", p.Name, p.TimeDimension, m.Name)
			case d.Type != TypeTime:
				add(p.Line, "pre-aggregation '%s': time_dimension '%s' isn't of type time", p.Name, p.TimeDimension)
			}
			if !slices.Contains(Granularities, p.Granularity) {
				add(p.Line, "pre-aggregation '%s': granularity must be one of %s", p.Name, strings.Join(Granularities, ", "))
			}
		} else if p.Granularity != "" {
			add(p.Line, "pre-aggregation '%s': granularity needs a time_dimension", p.Name)
		}
		if p.RefreshEveryMinutes != 0 && (p.RefreshEveryMinutes < 5 || p.RefreshEveryMinutes > 10080) {
			add(p.Line, "pre-aggregation '%s': refresh_every_minutes must be between 5 and 10080", p.Name)
		}
	}
	return ps
}

// splitMember is (cube, member) of "cube.member", or (dflt, s) of a bare "member".
func splitMember(dflt, s string) (string, string) {
	if c, m, ok := strings.Cut(s, "."); ok {
		return c, m
	}
	return dflt, s
}
