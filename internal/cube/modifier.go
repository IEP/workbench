package cube

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/IEP/workbench/internal/duck"
)

// Modifiers are time operations on a panel's measures, written after the measure with a colon in a
// query's measures (ei.co2:yoy, ei.co2:cagr(2015,2025)): no new query field, so saved queries stay
// readable by older clients. A query with modifiers compiles to up to three stages:
//
//	base:    the ordinary query (stage 1), with year filters, order and limit left out; may be served
//	         by a pre-aggregation.
//	series:  per-row modifiers as windows over base, partitioned by every dimension but the year (stage 2).
//	final:   year filters, order and limit; or, for per-entity modifiers, a GROUP BY of every dimension
//	         but the year, reducing each entity's years to one row (stage 3).
//
// Year filters apply after the windows so the first year in range still has a YoY and index(1990)
// finds 1990 when the range starts later. A missing year is not filled: a change across a gap is NULL.

// modifierInfo describes one modifier: its arguments and whether it reduces an entity's years to one row.
type modifierInfo struct {
	args      string // "", "year", "years", "number", "numbers", "measure"
	perEntity bool
	// Needs the panel's year among the query's dimensions.
	needsYear bool
	doc       string
}

// Modifiers are the modifiers by name.
var Modifiers = map[string]modifierInfo{
	"yoy":              {needsYear: true, doc: "change from the previous year, in %"},
	"diff":             {needsYear: true, doc: "change from the previous year, in the measure's unit"},
	"index":            {args: "year", needsYear: true, doc: "value ÷ the value in a base year × 100: index(1990)"},
	"share_of":         {args: "measure", doc: "value ÷ another measure × 100: share_of(ei.world_co2)"},
	"rank":             {doc: "rank among the entities, per year (1 = largest)"},
	"cagr":             {args: "years", perEntity: true, doc: "compound annual growth between two years, in %: cagr(2015,2025)"},
	"peak":             {perEntity: true, doc: "the largest value"},
	"peak_year":        {perEntity: true, doc: "the year of the largest value (the first, on a tie)"},
	"first_year_above": {args: "number", perEntity: true, doc: "the first year the value is above x: first_year_above(10)"},
	"years_between":    {args: "numbers", perEntity: true, doc: "years from first above a to first above b: years_between(1,10)"},
}

// ModifierNames are the modifiers, per-row ones first.
var ModifierNames = []string{"yoy", "diff", "index", "share_of", "rank", "cagr", "peak", "peak_year", "first_year_above", "years_between"}

// ModifierHelp is one line per modifier: its name, what it computes and whether it gives one row per
// entity.
func ModifierHelp() []string {
	out := make([]string, len(ModifierNames))
	for i, n := range ModifierNames {
		info := Modifiers[n]
		out[i] = n + ": " + info.doc
		if info.perEntity {
			out[i] += " (one row per entity)"
		}
	}
	return out
}

// modifier is a measure with a modifier, resolved.
type modifier struct {
	key   string // the output column: cube.member:name(args), without spaces
	base  selected
	name  string
	args  []string
	other selected // share_of's measure
	info  modifierInfo
}

// HasModifier reports whether a query measure carries a modifier.
func HasModifier(measure string) bool { return strings.Contains(measure, ":") }

// splitModifier reads "cube.member:name(a, b)" into its parts; key is its canonical form.
func splitModifier(s string) (member, name string, args []string, key string, err error) {
	member, mod, _ := strings.Cut(strings.TrimSpace(s), ":")
	member, mod = strings.TrimSpace(member), strings.TrimSpace(mod)
	name = mod
	if open := strings.IndexByte(mod, '('); open >= 0 {
		if !strings.HasSuffix(mod, ")") {
			return "", "", nil, "", fmt.Errorf("'%s': close the modifier's arguments with )", s)
		}
		name = strings.TrimSpace(mod[:open])
		for a := range strings.SplitSeq(mod[open+1:len(mod)-1], ",") {
			args = append(args, strings.TrimSpace(a))
		}
	}
	if _, ok := Modifiers[name]; !ok {
		return "", "", nil, "", fmt.Errorf("'%s': '%s' isn't a modifier (use one of %s)", s, name, strings.Join(ModifierNames, ", "))
	}
	key = member + ":" + name
	if args != nil {
		key += "(" + strings.Join(args, ",") + ")"
	}
	return member, name, args, key, nil
}

// canonicalMember is a query member with any modifier in its canonical form (for order entries).
func (s Schema) canonicalMember(member string) string {
	if !HasModifier(member) {
		return member
	}
	if md, err := s.resolveModifier(member); err == nil {
		return md.key
	}
	return member
}

// resolveModifier resolves one modified measure.
func (s Schema) resolveModifier(full string) (modifier, error) {
	member, name, args, _, err := splitModifier(full)
	if err != nil {
		return modifier{}, err
	}
	md := modifier{name: name, args: slices.Clone(args), info: Modifiers[name]}
	if md.base, err = s.member(member); err != nil {
		return modifier{}, err
	}
	if md.base.kind != KindMeasure {
		return modifier{}, fmt.Errorf("'%s': modifiers apply to measures, and '%s' is a %s", full, member, md.base.kind)
	}
	if !s[md.base.cube].Panel.Defined() {
		return modifier{}, fmt.Errorf("'%s': modifiers apply to the measures of a panel (a cube with a panel: block), and '%s' isn't one", full, md.base.cube)
	}
	want := map[string]int{"": 0, "year": 1, "years": 2, "number": 1, "numbers": 2, "measure": 1}[md.info.args]
	usage := "ei.co2:" + name
	if md.info.args != "" {
		_, usage, _ = strings.Cut(md.info.doc, ": ")
	}
	if len(args) != want {
		return modifier{}, fmt.Errorf("'%s': %s takes %d argument(s), as in %s", full, name, want, usage)
	}
	switch md.info.args {
	case "year", "years":
		var ys []int
		for i, a := range args {
			y, err := strconv.Atoi(a)
			if err != nil {
				return modifier{}, fmt.Errorf("'%s': '%s' isn't a year (write it as 1990)", full, a)
			}
			ys = append(ys, y)
			md.args[i] = strconv.Itoa(y) // spliced into the SQL: only the number as Go writes it
		}
		if len(ys) == 2 && ys[0] >= ys[1] {
			return modifier{}, fmt.Errorf("'%s': the first year must come before the second", full)
		}
	case "number", "numbers":
		var xs []float64
		for i, a := range args {
			x, err := strconv.ParseFloat(a, 64)
			if err != nil || math.IsInf(x, 0) || math.IsNaN(x) {
				return modifier{}, fmt.Errorf("'%s': '%s' isn't a number", full, a)
			}
			xs = append(xs, x)
			md.args[i] = strconv.FormatFloat(x, 'g', -1, 64)
		}
		if len(xs) == 2 && xs[0] >= xs[1] {
			return modifier{}, fmt.Errorf("'%s': the first threshold must be below the second", full)
		}
	case "measure":
		other := args[0]
		if !strings.Contains(other, ".") {
			md.args[0] = md.base.cube + "." + other
		}
		if !strings.Contains(other, ".") {
			other = md.base.cube + "." + other
		}
		if HasModifier(other) {
			return modifier{}, fmt.Errorf("'%s': share_of takes a plain measure", full)
		}
		if md.other, err = s.member(other); err != nil {
			return modifier{}, fmt.Errorf("'%s': %w", full, err)
		}
		if md.other.kind != KindMeasure {
			return modifier{}, fmt.Errorf("'%s': share_of takes a measure, and '%s' is a %s", full, other, md.other.kind)
		}
	}
	md.key = member + ":" + name
	if len(md.args) > 0 {
		md.key += "(" + strings.Join(md.args, ",") + ")"
	}
	return md, nil
}

// title is the modifier's column title, e.g. "Revenue (YoY %)".
func (md modifier) title() string {
	t := md.base.title
	switch md.name {
	case "yoy":
		return t + " (YoY %)"
	case "diff":
		return t + " (change)"
	case "index":
		return t + " (index, " + md.args[0] + " = 100)"
	case "share_of":
		return t + " (% of " + md.other.title + ")"
	case "rank":
		return t + " (rank)"
	case "cagr":
		return t + " (CAGR " + md.args[0] + "–" + md.args[1] + ", %)"
	case "peak":
		return t + " (peak)"
	case "peak_year":
		return t + " (peak year)"
	case "first_year_above":
		return t + " (first year above " + md.args[0] + ")"
	case "years_between":
		return t + " (years from " + md.args[0] + " to " + md.args[1] + ")"
	}
	return t + " (" + md.name + ")"
}

func (md modifier) column() Column {
	c := Column{Key: md.key, Title: md.title(), Type: TypeNumber, Kind: KindMeasure}
	if md.name == "diff" || md.name == "peak" {
		c.Format, c.Unit = md.base.fmt, md.base.unit
	}
	return c
}

// checkModifiers enforces the rules on a query with modifiers.
func (p *plan) checkModifiers() error {
	panel := p.mods[0].base.cube
	year := panelYear(panel)
	hasYear := slices.ContainsFunc(p.dims, func(d selected) bool { return d.key == year })
	perEntity := p.mods[0].info.perEntity
	for _, md := range p.mods {
		if md.base.cube != panel {
			return fmt.Errorf("'%s' and '%s': modifiers in one query apply to one panel's measures; query each panel separately", p.mods[0].key, md.key)
		}
		if md.info.perEntity != perEntity {
			row, ent := p.mods[0].key, md.key
			if perEntity {
				row, ent = ent, row
			}
			return fmt.Errorf("'%s' gives a row per year and '%s' one per entity: ask for them in two queries", row, ent)
		}
		if md.info.needsYear && !hasYear {
			return fmt.Errorf("'%s' compares years: add %s to the dimensions", md.key, year)
		}
		if md.name == "rank" && !slices.ContainsFunc(p.dims, func(d selected) bool { return d.key == panelEntity(panel) }) {
			return fmt.Errorf("'%s' ranks entities: add %s to the dimensions", md.key, panelEntity(panel))
		}
	}
	if !perEntity {
		return nil
	}
	for _, d := range p.dims {
		if d.kind == KindTime {
			return fmt.Errorf("'%s' gives one row per entity: drop the time dimension %s", p.mods[0].key, d.key)
		}
	}
	for _, k := range p.outputs {
		if !HasModifier(k) {
			return fmt.Errorf("'%s' gives one row per entity, and '%s' has a value per year: ask for it in another query", p.mods[0].key, k)
		}
	}
	for _, o := range p.order {
		if o.Member == year {
			return fmt.Errorf("can't order by %s: '%s' gives one row per entity, without years", year, p.mods[0].key)
		}
	}
	return nil
}

// compileModifiers compiles a query with modifiers into its stages.
func (p *plan) compileModifiers(opts Options) (Compiled, error) {
	if err := p.checkModifiers(); err != nil {
		return Compiled{}, err
	}
	panel := p.mods[0].base.cube
	yearKey := panelYear(panel)
	perEntity := p.mods[0].info.perEntity

	// Stage 1: the plain query over every measure the modifiers read, by the query's dimensions and the
	// year, without year filters, order or limit.
	base := *p
	base.mods, base.order, base.limit = nil, nil, 0
	base.dims = slices.Clone(p.dims)
	needsYear := perEntity || slices.ContainsFunc(p.mods, func(md modifier) bool { return md.info.needsYear })
	if needsYear && !slices.ContainsFunc(base.dims, func(d selected) bool { return d.key == yearKey }) {
		y, err := p.schema.member(yearKey)
		if err != nil {
			return Compiled{}, err
		}
		base.dims = append(base.dims, y)
	}
	var yearFilters []resolvedFilter
	base.filters = nil
	for _, f := range p.filters {
		if f.member.key == yearKey {
			yearFilters = append(yearFilters, f)
		} else {
			base.filters = append(base.filters, f)
		}
	}
	if err := base.checkEntities(); err != nil {
		return Compiled{}, err
	}
	b := &sqlBuilder{}
	inner, err := base.stage(opts, b)
	if err != nil {
		return Compiled{}, err
	}

	col := duck.Ident
	y := col(yearKey)
	var others, nonEntity []string // partitions: every dimension but the year; every one but the entity
	for _, d := range base.dims {
		if d.key != yearKey {
			others = append(others, col(d.key))
		}
		if d.key != panelEntity(panel) {
			nonEntity = append(nonEntity, col(d.key))
		}
	}
	over := func(parts []string, order string) string {
		var s []string
		if len(parts) > 0 {
			s = append(s, "PARTITION BY "+strings.Join(parts, ", "))
		}
		if order != "" {
			s = append(s, "ORDER BY "+order)
		}
		return "(" + strings.Join(s, " ") + ")"
	}
	var where []string
	for _, f := range yearFilters {
		where = append(where, b.condition(y, f))
	}

	var sb strings.Builder
	sb.WriteString("WITH base AS (\n" + indent(inner.SQL) + "\n)")
	var selects []string
	var columns []Column
	for _, d := range p.dims {
		if perEntity && d.key == yearKey {
			continue
		}
		selects = append(selects, col(d.key))
		columns = append(columns, Column{Key: d.key, Title: d.title, Type: d.typ, Format: d.fmt, Kind: d.kind})
	}
	byKey := map[string]modifier{}
	for _, md := range p.mods {
		byKey[md.key] = md
	}
	if !perEntity {
		var series []string
		w := over(others, y)
		for _, md := range p.mods {
			m := col(md.base.key)
			prevYear := "lag(" + y + ") OVER " + w + " = " + y + " - 1"
			var expr string
			switch md.name {
			case "yoy":
				expr = "CASE WHEN " + prevYear + " THEN 100.0 * (" + m + " - lag(" + m + ") OVER " + w + ") / nullif(lag(" + m + ") OVER " + w + ", 0) END"
			case "diff":
				expr = "CASE WHEN " + prevYear + " THEN " + m + " - lag(" + m + ") OVER " + w + " END"
			case "index":
				expr = "100.0 * " + m + " / nullif(max(" + m + ") FILTER (WHERE " + y + " = " + md.args[0] + ") OVER " + over(others, "") + ", 0)"
			case "share_of":
				expr = "100.0 * " + m + " / nullif(" + col(md.other.key) + ", 0)"
			case "rank":
				expr = "CASE WHEN " + m + " IS NOT NULL THEN rank() OVER " + over(nonEntity, m+" DESC") + " END"
			}
			series = append(series, expr+" AS "+col(md.key))
		}
		sb.WriteString(",\nseries AS (\n  SELECT\n    base.*,\n    " + strings.Join(series, ",\n    ") + "\n  FROM base\n)")
		for _, k := range p.outputs {
			selects = append(selects, col(k))
			if md, ok := byKey[k]; ok {
				columns = append(columns, md.column())
			} else {
				columns = append(columns, p.measureColumn(k))
			}
		}
		sb.WriteString("\n" + statement{selects: selects, from: "series", where: where, order: p.orderBy(), limit: p.limit}.String())
	} else {
		for _, k := range p.outputs {
			md := byKey[k]
			m := col(md.base.key)
			at := func(year string) string { return "max(" + m + ") FILTER (WHERE " + y + " = " + year + ")" }
			above := func(x string) string { return "min(" + y + ") FILTER (WHERE " + m + " > " + x + ")" }
			var expr string
			switch md.name {
			case "cagr":
				a, z := at(md.args[0]), at(md.args[1])
				expr = "CASE WHEN " + a + " > 0 AND " + z + " >= 0 THEN 100.0 * (power(" + z + " / " + a + ", 1.0 / (" + md.args[1] + " - " + md.args[0] + ")) - 1) END"
			case "peak":
				expr = "max(" + m + ")"
			case "peak_year":
				expr = "CASE WHEN max(" + m + ") IS NOT NULL THEN first(" + y + " ORDER BY " + m + " DESC NULLS LAST, " + y + ") END"
			case "first_year_above":
				expr = above(md.args[0])
			case "years_between":
				expr = above(md.args[1]) + " - " + above(md.args[0])
			}
			selects = append(selects, expr+" AS "+col(md.key))
			columns = append(columns, md.column())
		}
		sb.WriteString("\n" + statement{selects: selects, from: "base", where: where, group: len(others) > 0, order: p.orderBy(), limit: p.limit}.String())
	}
	if len(b.params) > maxQueryParams {
		return Compiled{}, fmt.Errorf("too many filter values (%d; at most %d)", len(b.params), maxQueryParams)
	}
	return Compiled{SQL: sb.String(), Params: b.params, Columns: columns, PreAggregation: inner.PreAggregation, RefreshedAt: inner.RefreshedAt, Notes: base.notes}, nil
}

// measureColumn is the output column of a plain measure the query selects.
func (p *plan) measureColumn(key string) Column {
	for _, m := range p.measures {
		if m.key == key {
			return Column{Key: m.key, Title: m.title, Type: TypeNumber, Format: m.fmt, Kind: KindMeasure, Unit: m.unit}
		}
	}
	return Column{Key: key, Title: key, Type: TypeNumber, Kind: KindMeasure}
}

func indent(s string) string { return "  " + strings.ReplaceAll(s, "\n", "\n  ") }
