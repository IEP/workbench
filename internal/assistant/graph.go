package assistant

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/checks"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/search"
)

// The workspace graph tools: search, lineage, a cube's members in full and the entity registry. They
// point the model at what the workspace already agreed on (certified analyses, cube measures) before it
// writes SQL of its own.

// Bounds on what the graph tools return.
const (
	lineageNodes   = 40 // per direction
	mentionedCells = 10
	maxEntityHits  = 25
	groupMembers   = 200
)

// searchWorkspace is one line per hit: kind, name, where it is and the matching line.
func (t *Tools) searchWorkspace(ctx context.Context, access entities.WorkspaceAccess, in map[string]any) (string, error) {
	q, err := text(in, "query")
	if err != nil {
		return "", err
	}
	hits, err := t.search.Search(ctx, access, q, clamp(limitArg(in, 20), 50))
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return fmt.Sprintf("Nothing in the workspace matches '%s'.", q), nil
	}
	var status map[string]entities.AnalysisStatus
	named := func(h entities.SearchHit) bool {
		return h.Kind != entities.SearchCell && h.Kind != entities.SearchNotebook
	}
	if slices.ContainsFunc(hits, named) {
		if status, err = t.statuses(ctx, access); err != nil {
			return "", err
		}
	}
	var sb strings.Builder
	sb.WriteString("kind\tname\twhere\tmatch\n")
	for _, h := range hits {
		where := string(h.Kind)
		switch h.Kind {
		case entities.SearchCell:
			where = fmt.Sprintf("notebook %q cell %d (%s)", oneLine(h.NotebookTitle), h.CellPosition+1, h.CellKind)
		case entities.SearchTable:
			where = "table" + statusNote(status[strings.ToLower(h.Table)])
		case entities.SearchColumn:
			where = "column of " + h.Table + statusNote(status[strings.ToLower(h.Table)])
		case entities.SearchAnalysis:
			where = "analysis" + statusNote(status[strings.ToLower(h.Title)])
		case entities.SearchEntity:
			where = "entity registry"
		}
		fmt.Fprintf(&sb, "%s\t%s\t%s\t%s\n", h.Kind, oneLine(h.Title), where, oneLine(h.Snippet))
	}
	return sb.String(), nil
}

// statuses are the analyses' trust statuses by lower-cased name.
func (t *Tools) statuses(ctx context.Context, access entities.WorkspaceAccess) (map[string]entities.AnalysisStatus, error) {
	l, err := t.catalog.Lineage(ctx, access)
	if err != nil {
		return nil, err
	}
	out := map[string]entities.AnalysisStatus{}
	for _, n := range l.Nodes {
		if n.Status != "" {
			out[strings.ToLower(n.ID)] = n.Status
		}
	}
	return out, nil
}

func statusNote(s entities.AnalysisStatus) string {
	switch s {
	case entities.StatusCertified:
		return ", certified: reuse it"
	case entities.StatusDeprecated:
		return ", DEPRECATED: don't build on it"
	}
	return ""
}

// reached is a lineage node found from the start, how many steps away and through which node.
type reached struct {
	node  analysis.LineageNode
	depth int
	via   string
}

// lineage is what a table, analysis or cube reads (upstream) and what reads it (downstream), with
// trust, broken reads and failing checks on each, and the notebook cells that mention it.
func (t *Tools) lineage(ctx context.Context, access entities.WorkspaceAccess, in map[string]any) (string, error) {
	name, err := text(in, "name")
	if err != nil {
		return "", err
	}
	dir := strings.ToLower(strings.TrimSpace(optString(in, "direction")))
	if dir == "" {
		dir = "both"
	}
	if dir != "upstream" && dir != "downstream" && dir != "both" {
		return "", badInput("direction must be upstream, downstream or both")
	}
	depth := clamp(intArg(in, "depth", 3), 10)
	l, err := t.catalog.Lineage(ctx, access)
	if err != nil {
		return "", err
	}
	nodes := map[string]analysis.LineageNode{}
	for _, n := range l.Nodes {
		nodes[strings.ToLower(n.ID)] = n
	}
	key := strings.ToLower(strings.TrimSpace(name))
	start, ok := nodes[key]
	if !ok || start.Kind == "missing" {
		start, ok = nodes["cube:"+strings.TrimPrefix(key, "cube:")]
		if !ok {
			return "", badInput("Nothing named '%s' in the workspace's lineage. Call list_tables or list_cubes.", name)
		}
	}
	key = strings.ToLower(start.ID)
	failing, err := t.failingChecks(ctx, access)
	if err != nil {
		return "", err
	}
	up, down := map[string][]string{}, map[string][]string{}
	for _, e := range l.Edges {
		from, to := strings.ToLower(e.From), strings.ToLower(e.To)
		up[to] = append(up[to], from)
		down[from] = append(down[from], to)
	}

	var sb strings.Builder
	sb.WriteString(nodeLine(start, failing) + "\n")
	if start.Kind != "cube" {
		if _, also := nodes["cube:"+key]; also {
			fmt.Fprintf(&sb, "(A cube is also named %s: lineage cube:%s shows it.)\n", start.Label, start.Label)
		}
	}
	walk := func(title string, edges map[string][]string, verb string) {
		found, more := bfs(key, edges, nodes, depth)
		if len(found) == 0 {
			fmt.Fprintf(&sb, "%s: nothing\n", title)
			return
		}
		fmt.Fprintf(&sb, "%s:\n", title)
		for _, r := range found {
			line := "  " + nodeLine(r.node, failing)
			if r.depth > 1 {
				line += fmt.Sprintf(" — %s %s", verb, nodes[r.via].Label)
			}
			sb.WriteString(line + "\n")
		}
		if more > 0 {
			fmt.Fprintf(&sb, "  … and %d more (lower depth to narrow it)\n", more)
		}
	}
	if dir != "downstream" {
		walk("Upstream (what it reads)", up, "read by")
	}
	if dir != "upstream" {
		walk("Downstream (what reads it)", down, "reads")
	}
	if cells, err := t.mentions(ctx, access, start.Label); err != nil {
		return "", err
	} else if len(cells) > 0 {
		fmt.Fprintf(&sb, "Notebook cells mentioning %s (text match):\n", start.Label)
		for _, c := range cells {
			sb.WriteString("  " + c + "\n")
		}
	}
	return sb.String(), nil
}

// bfs walks edges from start, breadth first so each node shows at its nearest distance.
func bfs(start string, edges map[string][]string, nodes map[string]analysis.LineageNode, depth int) (found []reached, more int) {
	seen := map[string]bool{start: true}
	frontier := []string{start}
	for d := 1; d <= depth && len(frontier) > 0; d++ {
		var next []string
		for _, from := range frontier {
			for _, to := range edges[from] {
				if seen[to] {
					continue
				}
				seen[to] = true
				next = append(next, to)
				if len(found) >= lineageNodes {
					more++
					continue
				}
				n, ok := nodes[to]
				if !ok {
					n = analysis.LineageNode{ID: to, Kind: "missing", Label: to, Broken: true}
				}
				found = append(found, reached{node: n, depth: d, via: from})
			}
		}
		frontier = next
	}
	return found, more
}

// nodeLine is a node's name, kind and what to know about it.
func nodeLine(n analysis.LineageNode, failing map[string][]string) string {
	attrs := []string{n.Kind}
	if n.Detail != "" && n.Detail != n.Kind && n.Kind != "missing" {
		attrs = append(attrs, oneLine(n.Detail))
	}
	if n.Rows.Valid {
		attrs = append(attrs, strconv.FormatInt(n.Rows.Int64, 10)+" rows")
	}
	line := n.Label + " (" + strings.Join(attrs, ", ") + ")"
	switch n.Status {
	case entities.StatusCertified:
		line += " CERTIFIED: reuse it rather than rebuilding the numbers"
	case entities.StatusDeprecated:
		line += " DEPRECATED: don't build on it (describe_table says why)"
	}
	switch {
	case n.Kind == "missing":
		line += " NOT FOUND: read but no longer in the workspace"
	case n.Broken:
		line += " BROKEN: reads a table that's gone"
	}
	if n.Kind != "cube" {
		for _, c := range failing[strings.ToLower(n.ID)] {
			line += "; failing check: " + c
		}
	}
	return line
}

// failingChecks are the failing (or unrunnable) checks by lower-cased table, described.
func (t *Tools) failingChecks(ctx context.Context, access entities.WorkspaceAccess) (map[string][]string, error) {
	out := map[string][]string{}
	if t.checks == nil {
		return out, nil
	}
	list, err := t.checks.List(ctx, access, "")
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if !c.Latest.Status.Failing() {
			continue
		}
		verb := "fails"
		if c.Latest.Status == entities.CheckErrored {
			verb = "couldn't run"
		}
		k := strings.ToLower(c.Table)
		out[k] = append(out[k], fmt.Sprintf("%q %s (%s)", checks.Describe(c), verb, c.Severity))
	}
	return out, nil
}

// mentions are the notebook cells whose text holds name: a substring match, so a guide rather than a
// dependency list.
func (t *Tools) mentions(ctx context.Context, access entities.WorkspaceAccess, name string) ([]string, error) {
	if t.search == nil {
		return nil, nil
	}
	hits, err := t.search.Search(ctx, access, `"`+strings.ReplaceAll(name, `"`, "")+`"`, search.MaxLimit)
	if apperr.KindOf(err) == apperr.KindInvalid {
		return nil, nil // too short to look up
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, h := range hits {
		if h.Kind != entities.SearchCell || len(out) == mentionedCells {
			continue
		}
		out = append(out, fmt.Sprintf("notebook %q cell %d (%s)", oneLine(h.NotebookTitle), h.CellPosition+1, h.CellKind))
	}
	return out, nil
}

// describeCube is one cube's members in full, its panel and its joins: enough to pick measures by
// meaning. No SQL: cube-only mode offers it too.
func (t *Tools) describeCube(ctx context.Context, access entities.WorkspaceAccess, in map[string]any) (string, error) {
	name, err := text(in, "cube")
	if err != nil {
		return "", err
	}
	all, err := t.cubes.List(ctx, access)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(all, func(c cube.Info) bool { return strings.EqualFold(c.Cube.Name, strings.TrimSpace(name)) })
	if i < 0 {
		return "", badInput("No cube named '%s'. Call list_cubes.", name)
	}
	m := all[i].Model
	if m.Name == "" {
		return "", badInput("Cube '%s' doesn't validate any more, so it can't be queried: %s", all[i].Cube.Name, oneLine(all[i].Problems.Error()))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "cube %s%s\n", m.Name, describeMember(m.Title, m.Description))
	if p := m.Panel; p.Defined() {
		fmt.Fprintf(&sb, "Panel: one value per entity, year and measure. %s.entity is the entity, %s.year the year (an integer).\n", m.Name, m.Name)
		switch {
		case p.Registry():
			fmt.Fprintf(&sb, "Entities resolve through the workspace's entity registry: %[1]s.entity is the registry code (IDN), "+
				"%[1]s.entity_name its name, %[1]s.entity_kind country, region or aggregate, and %[1]s.group a registry group "+
				"(filter %[1]s.group equals sea6; memberships hold for their years). The entities tool looks up codes and groups. "+
				"Additive measures summed over entities add up countries only, unless the query groups or filters by %[1]s.entity_kind.\n", m.Name)
		case strings.TrimSpace(p.KindColumn) != "":
			fmt.Fprintf(&sb, "%[1]s.entity_kind says what each entity is (countries, regions, totals): summing an additive measure "+
				"over entities needs a filter on it or it as a dimension.\n", m.Name)
		}
		fmt.Fprintf(&sb, "Measure values not listed are reachable by their slug (\"Wind generation\" → %s.wind_generation).\n", m.Name)
		fmt.Fprintf(&sb, "Modifiers, written after a measure (%s.<measure>:yoy):\n", m.Name)
		for _, h := range cube.ModifierHelp() {
			sb.WriteString("  " + h + "\n")
		}
	}
	if len(m.Joins) > 0 {
		sb.WriteString("Joins (the joined cube's dimensions can be used with this cube's measures):\n")
		for _, j := range m.Joins {
			fmt.Fprintf(&sb, "  %s (%s)\n", j.Name, j.Relationship)
		}
	}
	sb.WriteString("Dimensions:\n")
	for _, d := range m.Dimensions {
		extra := ""
		if d.PrimaryKey {
			extra += ", primary key"
		}
		if d.Format != "" {
			extra += ", format " + d.Format
		}
		fmt.Fprintf(&sb, "  %s.%s (%s%s)%s\n", m.Name, d.Name, d.Type, extra, describeMember(d.Title, d.Description))
	}
	if len(m.Measures) > 0 {
		sb.WriteString("Measures:\n")
	}
	for _, x := range m.Measures {
		attrs := []string{x.Type}
		if x.Unit != "" {
			attrs = append(attrs, "unit "+x.Unit)
		}
		if x.Format != "" {
			attrs = append(attrs, "format "+x.Format)
		}
		if x.Panel.NonAdditive {
			attrs = append(attrs, "not additive: group by entity or filter to one")
		}
		if x.Panel.Value != "" && !x.Panel.Slug {
			attrs = append(attrs, fmt.Sprintf("rows whose measure is %q", x.Panel.Value))
		}
		fmt.Fprintf(&sb, "  %s.%s (%s)%s\n", m.Name, x.Name, strings.Join(attrs, "; "), describeMember(x.Title, x.Description))
	}
	if len(m.Segments) > 0 {
		sb.WriteString("Segments (named filters):\n")
	}
	for _, s := range m.Segments {
		fmt.Fprintf(&sb, "  %s.%s%s\n", m.Name, s.Name, describeMember(s.Title, s.Description))
	}
	if len(m.PreAggregations) > 0 {
		names := make([]string, len(m.PreAggregations))
		for i, p := range m.PreAggregations {
			names[i] = p.Name
		}
		fmt.Fprintf(&sb, "Pre-aggregations (used by themselves when a query fits): %s\n", strings.Join(names, ", "))
	}
	return sb.String(), nil
}

// entityLookup resolves names to registry codes and lists groups, so panel filters use codes and group
// names the registry knows.
func (t *Tools) entityLookup(ctx context.Context, access entities.WorkspaceAccess, in map[string]any) (string, error) {
	reg, err := t.registry.Registry(ctx, access)
	if err != nil {
		return "", err
	}
	if len(reg.Entities) == 0 {
		return "The workspace's entity registry is empty: panels use entity names as their sources write them.", nil
	}
	query := strings.TrimSpace(optString(in, "query"))
	group := strings.ToLower(strings.TrimSpace(optString(in, "group")))
	byCode := map[string]entities.Entity{}
	for _, e := range reg.Entities {
		byCode[e.Code] = e
	}
	memberOf := map[string][]entities.GroupMember{}
	for _, m := range reg.Members {
		memberOf[m.Code] = append(memberOf[m.Code], m)
	}
	var sb strings.Builder
	if group == "" && query == "" {
		kinds := map[entities.EntityKind]int{}
		for _, e := range reg.Entities {
			kinds[e.Kind]++
		}
		counts := make([]string, 0, len(entities.EntityKinds))
		for _, k := range entities.EntityKinds {
			counts = append(counts, fmt.Sprintf("%d %s", kinds[k], k))
		}
		fmt.Fprintf(&sb, "%d entities (%s), %d aliases.\n", len(reg.Entities), strings.Join(counts, ", "), len(reg.Aliases))
		if len(reg.Groups) > 0 {
			sb.WriteString("Groups:\n")
		}
		for _, g := range reg.Groups {
			n := 0
			for _, m := range reg.Members {
				if m.Group == g.Name {
					n++
				}
			}
			fmt.Fprintf(&sb, "  %s%s: %d members\n", g.Name, describeMember(g.Title, ""), n)
		}
		sb.WriteString("Pass query (a name, alias or code) to resolve an entity, or group to list its members.\n")
		return sb.String(), nil
	}
	if group != "" {
		gi := slices.IndexFunc(reg.Groups, func(g entities.EntityGroup) bool { return g.Name == group })
		if gi < 0 {
			names := make([]string, len(reg.Groups))
			for i, g := range reg.Groups {
				names[i] = g.Name
			}
			return "", badInput("No group named '%s'. Groups: %s", group, strings.Join(names, ", "))
		}
		g := reg.Groups[gi]
		var lines []string
		for _, m := range reg.Members {
			if m.Group != g.Name {
				continue
			}
			e := byCode[m.Code]
			if query != "" && !entityMatches(e, reg.Aliases, query) {
				continue
			}
			lines = append(lines, fmt.Sprintf("  %s %s (%s)%s", e.Code, e.Name, e.Kind, span(m)))
		}
		fmt.Fprintf(&sb, "group %s%s: %d members", g.Name, describeMember(g.Title, ""), len(lines))
		if query != "" {
			fmt.Fprintf(&sb, " matching '%s'", query)
		}
		sb.WriteString("\n")
		for i, l := range lines {
			if i == groupMembers {
				fmt.Fprintf(&sb, "  … and %d more\n", len(lines)-i)
				break
			}
			sb.WriteString(l + "\n")
		}
		fmt.Fprintf(&sb, "On a registry panel, filter cube.group equals %s (memberships hold for their years).\n", g.Name)
		return sb.String(), nil
	}
	var exact, partial []entities.Entity
	key := entities.AliasKey(query)
	for _, e := range reg.Entities {
		switch {
		case strings.EqualFold(e.Code, query) || entities.AliasKey(e.Name) == key ||
			slices.ContainsFunc(reg.Aliases, func(a entities.EntityAlias) bool { return a.Code == e.Code && entities.AliasKey(a.Alias) == key }):
			exact = append(exact, e)
		case entityMatches(e, reg.Aliases, query):
			partial = append(partial, e)
		}
	}
	found := slices.Concat(exact, partial)
	if len(found) == 0 {
		return fmt.Sprintf("No entity matches '%s'. Panels keep names the registry doesn't know as written, with no kind.", query), nil
	}
	for i, e := range found {
		if i == maxEntityHits {
			fmt.Fprintf(&sb, "… and %d more: narrow the query\n", len(found)-i)
			break
		}
		fmt.Fprintf(&sb, "%s %s (%s)", e.Code, e.Name, e.Kind)
		var aliases []string
		for _, a := range reg.Aliases {
			if a.Code != e.Code {
				continue
			}
			s := strconv.Quote(a.Alias)
			if a.Source.Valid {
				s += " in " + a.Source.String
			}
			aliases = append(aliases, s)
		}
		if len(aliases) > 0 {
			sb.WriteString("; aliases " + strings.Join(aliases, ", "))
		}
		var groups []string
		for _, m := range memberOf[e.Code] {
			groups = append(groups, m.Group+span(m))
		}
		if len(groups) > 0 {
			sb.WriteString("; groups " + strings.Join(groups, ", "))
		}
		sb.WriteString("\n")
	}
	sb.WriteString("On a registry panel, filter cube.entity by code (equals IDN).\n")
	return sb.String(), nil
}

// entityMatches reports whether the entity's code, name or an alias contains query, ignoring case.
func entityMatches(e entities.Entity, aliases []entities.EntityAlias, query string) bool {
	q := entities.AliasKey(query)
	if strings.Contains(strings.ToLower(e.Code), q) || strings.Contains(strings.ToLower(e.Name), q) {
		return true
	}
	return slices.ContainsFunc(aliases, func(a entities.EntityAlias) bool {
		return a.Code == e.Code && strings.Contains(strings.ToLower(a.Alias), q)
	})
}

// span is a membership's years, or "" when it always holds.
func span(m entities.GroupMember) string {
	switch {
	case m.From.Valid && m.To.Valid:
		return fmt.Sprintf(" %d–%d", m.From.Int64, m.To.Int64)
	case m.From.Valid:
		return fmt.Sprintf(" from %d", m.From.Int64)
	case m.To.Valid:
		return fmt.Sprintf(" until %d", m.To.Int64)
	}
	return ""
}

// intArg is an integer argument (a number or numeric string), def when missing or not a number.
func intArg(in map[string]any, field string, def int) int {
	return limitArg(map[string]any{"limit": in[field]}, def)
}
