package analysis

import (
	"context"
	"slices"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

// LineageNode is a lineage graph node. Kind: source | analysis | table | view | external | missing;
// Broken: an analysis reading a table that's gone.
type LineageNode struct {
	ID     string
	Kind   string
	Label  string
	Detail string
	Broken bool
	Rows   null.Int
}

// LineageEdge says From is read by (or imported into) To; ids are LineageNode ids.
type LineageEdge struct {
	From string
	To   string
}

// Lineage is a workspace's data flow: imports and their remote origins, analyses, other tables, and
// what reads what.
type Lineage struct {
	Nodes []LineageNode
	Edges []LineageEdge
}

// isRemoteKind says whether an import's data still comes from somewhere; an uploaded or pasted file
// is a one-off copy.
func isRemoteKind(kind string) bool {
	switch kind {
	case "url", "s3", "postgresql", "mysql":
		return true
	}
	return false
}

// Lineage is the graph of imports, their remote origins, analyses and other tables.
func (c *Catalog) Lineage(ctx context.Context, access entities.WorkspaceAccess) (Lineage, error) {
	tables, err := c.objects(ctx, access)
	if err != nil {
		return Lineage{}, err
	}
	srcList, err := c.sources.List(ctx, access.WorkspaceID())
	if err != nil {
		return Lineage{}, err
	}
	all, err := c.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return Lineage{}, err
	}
	sources := map[string]entities.DataSource{}
	for _, d := range srcList {
		sources[d.TableName] = d
	}
	analyses := map[string]entities.Analysis{}
	for _, a := range all {
		analyses[a.Name] = a
	}
	exists := map[string]bool{}
	for _, t := range tables {
		exists[strings.ToLower(t.Name)] = true
	}

	var nodes []LineageNode
	index := map[string]int{}
	put := func(n LineageNode, replace bool) {
		if i, ok := index[n.ID]; ok {
			if replace {
				nodes[i] = n
			}
			return
		}
		index[n.ID] = len(nodes)
		nodes = append(nodes, n)
	}
	l := Lineage{Edges: []LineageEdge{}}
	for _, t := range tables {
		src, isSrc := sources[t.Name]
		an, isAn := analyses[t.Name]
		k := KindOf(t.Engine, isSrc, isAn)
		broken := isAn && slices.ContainsFunc(an.DependsOn, func(d string) bool { return !exists[strings.ToLower(d)] })
		detail := t.Engine
		switch k {
		case KindSource:
			detail = src.Origin.String
		case KindAnalysis:
			detail = string(an.Materialization)
		}
		put(LineageNode{ID: t.Name, Kind: string(k), Label: t.Name, Detail: detail, Broken: broken, Rows: t.Rows}, true)
		if isSrc && isRemoteKind(src.Kind) {
			ext := "ext:" + src.Kind + ":" + src.Origin.String
			put(LineageNode{ID: ext, Kind: "external", Label: src.Origin.String, Detail: src.Kind}, false)
			l.Edges = append(l.Edges, LineageEdge{From: ext, To: t.Name})
		}
	}
	for _, a := range all {
		if !exists[strings.ToLower(a.Name)] {
			continue // dropped outside the workbench
		}
		for _, d := range a.DependsOn {
			put(LineageNode{ID: d, Kind: "missing", Label: d, Detail: "not found", Broken: true}, false)
			l.Edges = append(l.Edges, LineageEdge{From: d, To: a.Name})
		}
		for _, f := range a.External {
			ext := "fn:" + a.Name + ":" + f
			put(LineageNode{ID: ext, Kind: "external", Label: f + "()", Detail: "table function"}, true)
			l.Edges = append(l.Edges, LineageEdge{From: ext, To: a.Name})
		}
	}
	l.Nodes = nodes
	return l, nil
}
