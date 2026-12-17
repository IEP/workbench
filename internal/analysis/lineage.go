package analysis

import (
	"context"
	"slices"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

// LineageNode is a lineage graph node. Kind: source | analysis | table | view | cube | external | missing;
// Broken: an analysis reading a table that's gone.
type LineageNode struct {
	ID     string
	Kind   string
	Label  string
	Detail string
	Broken bool
	Rows   null.Int
	// Analyses only: certified or deprecated.
	Status entities.AnalysisStatus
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
		put(LineageNode{
			ID: t.Name, Kind: string(k), Label: t.Name, Detail: detail, Broken: broken, Rows: t.Rows,
			Status: an.Trust.Status,
		}, true)
		if isSrc && isRemoteKind(src.Kind) {
			ext := "ext:" + src.Kind + ":" + src.Origin.String
			put(LineageNode{ID: ext, Kind: "external", Label: src.Origin.String, Detail: src.Kind}, false)
			l.Edges = append(l.Edges, LineageEdge{From: ext, To: t.Name})
		}
	}
	// Cubes read tables; their pre-aggregations are fed by the cube (not drawn from the tables again).
	cubes, err := c.cubes.List(ctx, access.WorkspaceID())
	if err != nil {
		return Lineage{}, err
	}
	cubeNode := map[int64]string{}
	for _, cb := range cubes {
		id := "cube:" + cb.Name
		cubeNode[cb.ID] = id
		broken := slices.ContainsFunc(cb.DependsOn, func(d string) bool { return !exists[strings.ToLower(d)] })
		put(LineageNode{ID: id, Kind: "cube", Label: cb.Name, Detail: "cube", Broken: broken}, true)
		for _, d := range cb.DependsOn {
			put(LineageNode{ID: d, Kind: "missing", Label: d, Detail: "not found", Broken: true}, false)
			l.Edges = append(l.Edges, LineageEdge{From: d, To: id})
		}
	}
	for _, a := range all {
		if !exists[strings.ToLower(a.Name)] {
			continue // dropped outside the workbench
		}
		if id, ok := cubeNode[a.CubeID.Int64]; ok && a.CubeID.Valid {
			l.Edges = append(l.Edges, LineageEdge{From: id, To: a.Name})
			continue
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
