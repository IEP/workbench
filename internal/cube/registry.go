package cube

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/workspace"
)

// A registry panel (entities: registry) reads its rows through the workspace's entity registry, joined
// at query time: each row's entity name is looked up among the registry's aliases (ignoring case and
// surrounding space; an alias for this cube's name or table wins over one for any source), so entity
// becomes the code and entity_name and entity_kind come from the registry. A name the registry doesn't
// know keeps its raw text as entity, with no name or kind: it stays in per-entity results, where it
// shows. The group dimension joins the time-bounded memberships, one row per group (a fan-out, so not
// a cube join); a group filter without it is a semi-join, so a country in two picked groups counts once.

// EntitiesRegistry is the panel block's entities value that turns the registry on.
const EntitiesRegistry = "registry"

// Registry reports whether entities resolve through the registry.
func (p Panel) Registry() bool { return p.Defined() && p.Entities == EntitiesRegistry }

// The columns a registry panel's rows gain.
const (
	regCode  = "__entity_code"
	regName  = "__entity_name"
	regKind  = "__entity_kind"
	regGroup = "__entity_group"
)

// KindCountry is the registry kind that panels add up across entities.
const KindCountry = "country"

// UsesRegistry reports whether any cube of the schema is a registry panel.
func (s Schema) UsesRegistry() bool {
	for _, m := range s {
		if m.Panel.Registry() {
			return true
		}
	}
	return false
}

// groups reports whether the plan groups cube's rows by registry group (fanning them out).
func (p *plan) groups(cube string) bool {
	return slices.ContainsFunc(p.dims, func(d selected) bool { return d.cube == cube && d.name == PanelGroup })
}

// choosesKind reports whether the query groups or filters cube by entity kind itself.
func (p *plan) choosesKind(cube string) bool {
	key := cube + "." + PanelEntityKind
	return slices.ContainsFunc(p.dims, func(d selected) bool { return d.key == key }) ||
		slices.ContainsFunc(p.filters, func(f resolvedFilter) bool { return f.member.key == key })
}

// guard applies the double-counting guard to cube, whose additive measure (cube.member) the query
// sums over several entities: with the registry only countries are kept, and the result says so; with
// a kind column and no registry the query is refused, since the rows mix countries with the regions
// and totals that contain them.
func (p *plan) guard(cube, measure string) error {
	m := p.schema[cube]
	if p.choosesKind(cube) {
		return nil
	}
	switch {
	case m.Panel.Registry():
		if p.guarded == nil {
			p.guarded = map[string]bool{}
		}
		p.guarded[cube] = true
		p.notes = append(p.notes, fmt.Sprintf("%s is added up over countries only (entity kind %s): regions, aggregates and names the entity registry doesn't know are left out. Group or filter by %s.%s to choose kinds yourself; workbench entities match lists the unknown names.",
			cube, KindCountry, cube, PanelEntityKind))
	case strings.TrimSpace(m.Panel.KindColumn) != "":
		return fmt.Errorf("'%s' would add up every %s (countries and the regions or totals that contain them): filter %s.%s to the kinds to add, add %s as a dimension, or resolve entities through the registry (entities: registry)",
			measure, m.Panel.KindColumn, cube, PanelEntityKind, panelEntity(cube))
	}
	return nil
}

// source is cube's rows as a query reads them: its table or SQL, through the registry for a registry
// panel (with one row per group when the plan groups by it).
func (p *plan) source(cube string) (string, error) {
	m := p.schema[cube]
	if !m.Panel.Registry() {
		return source(m), nil
	}
	e := newExpander(p.schema)
	ent, err := e.column(cube, m.Panel.Entity)
	if err != nil {
		return "", err
	}
	a := Alias(cube)
	names := []string{duck.String(strings.ToLower(cube))}
	if t := strings.TrimSpace(m.SQLTable); t != "" {
		names = append(names, duck.String(strings.ToLower(t)))
	}
	raw := "CAST(" + ent + " AS VARCHAR)"
	cols := []string{
		a + ".*",
		"coalesce(__wb_alias.code, " + raw + ") AS " + regCode,
		"__wb_entity.name AS " + regName,
		"__wb_entity.kind AS " + regKind,
	}
	joins := []string{
		// One code per name, whatever the registry holds: a source's own alias first.
		"LEFT JOIN (SELECT lower(trim(alias)) AS alias_key, arg_min(code, source IS NULL) AS code FROM " +
			workspace.RegistryAliases + " WHERE source IS NULL OR lower(source) IN (" + strings.Join(names, ", ") +
			") GROUP BY ALL) AS __wb_alias ON __wb_alias.alias_key = lower(trim(" + raw + "))",
		"LEFT JOIN " + workspace.RegistryEntities + " AS __wb_entity ON __wb_entity.code = __wb_alias.code",
	}
	if p.groups(cube) {
		year, err := e.column(cube, m.Panel.Time)
		if err != nil {
			return "", err
		}
		cols = append(cols, "__wb_group.group_name AS "+regGroup)
		joins = append(joins, "LEFT JOIN "+workspace.RegistryGroupMembers+" AS __wb_group ON __wb_group.code = __wb_alias.code AND "+
			memberIn("__wb_group", year))
	}
	return "(SELECT " + strings.Join(cols, ", ") + "\n  FROM " + source(m) + " AS " + a + "\n  " + strings.Join(joins, "\n  ") + ")", nil
}

// memberIn is the condition that membership row g holds in the year year.
func memberIn(g, year string) string {
	return year + " BETWEEN coalesce(" + g + ".from_year, " + year + ") AND coalesce(" + g + ".to_year, " + year + ")"
}

// isGroupFilter reports whether f filters a registry panel's group without the plan grouping by it:
// then it is a semi-join (groupCondition).
func (p *plan) isGroupFilter(f resolvedFilter) bool {
	m := p.schema[f.member.cube]
	return m != nil && m.Panel.Registry() && f.member.name == PanelGroup && !p.groups(f.member.cube)
}

// groupCondition is a group filter as a semi-join: the row's entity is (or, for the negative
// operators, isn't) in a matching group that year.
func (p *plan) groupCondition(e *expander, b *sqlBuilder, f resolvedFilter) (string, error) {
	cube := f.member.cube
	year, err := e.column(cube, p.schema[cube].Panel.Time)
	if err != nil {
		return "", err
	}
	in := "SELECT 1 FROM " + workspace.RegistryGroupMembers + " AS __wb_g WHERE __wb_g.code = " + Alias(cube) + "." + regCode +
		" AND " + memberIn("__wb_g", year)
	pos := f
	exists := "EXISTS"
	switch f.op {
	case OpNotEquals:
		pos.op, exists = OpEquals, "NOT EXISTS"
	case OpNotContains:
		pos.op, exists = OpContains, "NOT EXISTS"
	case OpNotSet:
		return "NOT EXISTS (" + in + ")", nil
	case OpSet:
		return "EXISTS (" + in + ")", nil
	}
	return exists + " (" + in + " AND " + b.condition("__wb_g.group_name", pos) + ")", nil
}

// guardConditions are the WHERE conditions of the guarded cubes.
func (p *plan) guardConditions() []string {
	var out []string
	for _, c := range slices.Sorted(maps.Keys(p.guarded)) {
		out = append(out, Alias(c)+"."+regKind+" = "+duck.String(KindCountry))
	}
	return out
}

// rollupGuarded reports whether a pre-aggregation of a registry panel with these dimensions keeps only
// countries: it spans entities and doesn't pick kinds.
func rollupGuarded(s Schema, cube string, dims []selected) bool {
	if !s[cube].Panel.Registry() {
		return false
	}
	rp := &plan{schema: s, dims: dims}
	return rp.spansEntities(cube) && !rp.choosesKind(cube)
}
