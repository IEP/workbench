package rpc

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/reference"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/search"
)

// CatalogHandler serves CatalogService: the workspace's tables, sources, profiles, refreshes and
// lineage.
type CatalogHandler struct {
	access    *Access
	catalog   *analysis.Catalog
	profiler  *analysis.Profiler
	refresher *refresh.Refresher
	sources   domain.DataSourceRepo
	imports   refresh.SourceRefresher
	macros    *analysis.MacroLibrary
	search    *search.Service
	refs      *reference.Service
}

var _ workbenchv1connect.CatalogServiceHandler = (*CatalogHandler)(nil)

// NewCatalogHandler builds the handler; imports refreshes snapshot sources.
func NewCatalogHandler(access *Access, catalog *analysis.Catalog, profiler *analysis.Profiler, refresher *refresh.Refresher,
	sources domain.DataSourceRepo, imports refresh.SourceRefresher, macros *analysis.MacroLibrary, search *search.Service,
	refs *reference.Service,
) *CatalogHandler {
	return &CatalogHandler{
		access: access, catalog: catalog, profiler: profiler, refresher: refresher, sources: sources, imports: imports,
		macros: macros, search: search, refs: refs,
	}
}

func (h *CatalogHandler) SearchWorkspace(ctx context.Context, req *connect.Request[v1.SearchWorkspaceRequest]) (*connect.Response[v1.SearchWorkspaceResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	hits, err := h.search.Search(ctx, a, req.Msg.Query, int(req.Msg.Limit))
	if err != nil {
		return nil, err
	}
	out := &v1.SearchWorkspaceResponse{Hits: make([]*v1.SearchHit, len(hits))}
	for i, hit := range hits {
		out.Hits[i] = searchHitToProto(hit)
	}
	return connect.NewResponse(out), nil
}

var searchKinds = map[entities.SearchKind]v1.SearchHitKind{
	entities.SearchNotebook: v1.SearchHitKind_SEARCH_HIT_KIND_NOTEBOOK,
	entities.SearchCell:     v1.SearchHitKind_SEARCH_HIT_KIND_CELL,
	entities.SearchAnalysis: v1.SearchHitKind_SEARCH_HIT_KIND_ANALYSIS,
	entities.SearchCube:     v1.SearchHitKind_SEARCH_HIT_KIND_CUBE,
	entities.SearchMacro:    v1.SearchHitKind_SEARCH_HIT_KIND_MACRO,
	entities.SearchTable:    v1.SearchHitKind_SEARCH_HIT_KIND_TABLE,
	entities.SearchColumn:   v1.SearchHitKind_SEARCH_HIT_KIND_COLUMN,
	entities.SearchEntity:   v1.SearchHitKind_SEARCH_HIT_KIND_ENTITY,
}

func searchHitToProto(h entities.SearchHit) *v1.SearchHit {
	p := &v1.SearchHit{
		Kind: searchKinds[h.Kind], Id: h.ID, Title: h.Title, Snippet: h.Snippet, Line: toInt32(h.Line),
		NotebookId: h.NotebookID, NotebookTitle: h.NotebookTitle, CellPosition: toInt32(h.CellPosition),
		Table: h.Table, Column: h.Column,
	}
	if h.Kind == entities.SearchCell {
		p.CellKind = cellKindToProto(h.CellKind)
	}
	return p
}

func (h *CatalogHandler) ListMacros(ctx context.Context, req *connect.Request[v1.ListMacrosRequest]) (*connect.Response[v1.ListMacrosResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	all, err := h.macros.List(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &v1.ListMacrosResponse{Macros: make([]*v1.Macro, len(all))}
	for i, m := range all {
		out.Macros[i] = macroToProto(m)
	}
	return connect.NewResponse(out), nil
}

func (h *CatalogHandler) SetMacroNote(ctx context.Context, req *connect.Request[v1.SetMacroNoteRequest]) (*connect.Response[v1.SetMacroNoteResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	m, err := h.macros.SetNote(ctx, a, req.Msg.Name, req.Msg.Description)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetMacroNoteResponse{Macro: macroToProto(m)}), nil
}

func macroToProto(m analysis.Macro) *v1.Macro {
	p := &v1.Macro{Name: m.Name, Description: m.Description, UsedBy: m.UsedBy, Notebooks: m.Notebooks, Signatures: make([]*v1.MacroSignature, len(m.Signatures))}
	for i, s := range m.Signatures {
		p.Signatures[i] = &v1.MacroSignature{Params: s.Params, Definition: s.Definition}
	}
	return p
}

func (h *CatalogHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewCatalogServiceHandler(h, opts...)
}

func (h *CatalogHandler) ListSources(ctx context.Context, req *connect.Request[v1.ListSourcesRequest]) (*connect.Response[v1.ListSourcesResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	ss, err := h.sources.List(ctx, a.WorkspaceID())
	if err != nil {
		return nil, err
	}
	out := &v1.ListSourcesResponse{Sources: make([]*v1.Source, len(ss))}
	for i, s := range ss {
		out.Sources[i] = SourceToProto(s)
	}
	return connect.NewResponse(out), nil
}

func (h *CatalogHandler) RefreshSource(ctx context.Context, req *connect.Request[v1.RefreshSourceRequest]) (*connect.Response[v1.RefreshSourceResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	d, err := h.sources.Get(ctx, a.WorkspaceID(), req.Msg.SourceId)
	if err != nil {
		return nil, err
	}
	var s entities.DataSource
	if err := h.refresher.Guard(ctx, a, d.TableName, func() error {
		s, err = h.imports.RefreshSource(ctx, a, d.ID)
		return err
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RefreshSourceResponse{Source: SourceToProto(s)}), nil
}

func (h *CatalogHandler) GetTable(ctx context.Context, req *connect.Request[v1.GetTableRequest]) (*connect.Response[v1.GetTableResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	t, err := h.catalog.Describe(ctx, a, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetTableResponse{Table: tableDetailToProto(t)}), nil
}

func (h *CatalogHandler) SetTableNote(ctx context.Context, req *connect.Request[v1.SetTableNoteRequest]) (*connect.Response[v1.SetTableNoteResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	t, err := h.catalog.SetNote(ctx, a, m.Table, m.GetColumn(), m.Description)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetTableNoteResponse{Table: tableDetailToProto(t)}), nil
}

func columnsToProto(cols []analysis.Column) []*v1.Column {
	out := make([]*v1.Column, 0, len(cols))
	for _, c := range cols {
		out = append(out, &v1.Column{Name: c.Name, Type: c.Type, Description: c.Description})
	}
	return out
}

func tableDetailToProto(t analysis.Table) *v1.TableDetail {
	d := &v1.TableDetail{
		Name: t.Name, Kind: tableKindToProto(t.Kind), Engine: t.Engine, Rows: t.Rows.Ptr(), Bytes: t.Bytes.Ptr(),
		DependsOn: t.DependsOn, UsedBy: t.UsedBy, Description: t.Description, Columns: columnsToProto(t.Columns),
		Editable: t.Editable, System: t.System,
	}
	if t.Cube != "" {
		d.Cube = &t.Cube
	}
	if t.IsSource {
		d.Source = SourceToProto(t.Source)
	}
	if an := t.Analysis; t.IsAnalysis {
		d.Analysis = &v1.AnalysisRef{
			Id: an.ID, Materialization: materializationToProto(an.Materialization), Sql: an.SQL,
			RefreshedAt: tsNull(an.RefreshedAt), Params: analysis.Params(an.SQL),
			Status: analysisStatusToProto(an.Trust.Status), StatusNote: an.Trust.Note.Ptr(),
		}
	}
	// Only refreshable tables have a schedule: table analyses and remote imports.
	switch {
	case t.IsAnalysis && t.Analysis.Materialization == entities.MaterializeTable:
		d.Schedule = scheduleToProto(t.Analysis.Schedule)
	case t.IsSource && t.Source.Definition.Valid:
		d.Schedule = scheduleToProto(t.Source.Schedule)
	}
	return d
}

func (h *CatalogHandler) ProfileTable(ctx context.Context, req *connect.Request[v1.ProfileTableRequest]) (*connect.Response[v1.ProfileTableResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	p, err := h.profiler.Profile(ctx, a, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	out := &v1.ProfileTableResponse{Rows: p.Rows, Sampled: p.Sampled, Columns: make([]*v1.ColumnProfile, len(p.Columns))}
	for i, c := range p.Columns {
		cp := &v1.ColumnProfile{
			Name: c.Name, Type: c.Type, Nulls: c.Nulls, Distinct: c.Distinct, Min: c.Min.Ptr(), Max: c.Max.Ptr(),
			Quartiles: c.Quartiles, HasQuartiles: c.Quartiles != nil, HasTop: c.Top != nil,
		}
		for _, v := range c.Top {
			cp.Top = append(cp.Top, &v1.ValueCount{Value: v.Value, Count: v.Count})
		}
		out.Columns[i] = cp
	}
	return connect.NewResponse(out), nil
}

func (h *CatalogHandler) RefreshTable(ctx context.Context, req *connect.Request[v1.RefreshTableRequest]) (*connect.Response[v1.RefreshTableResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	msg, err := h.refresher.Refresh(ctx, a, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RefreshTableResponse{Message: msg}), nil
}

func (h *CatalogHandler) ScheduleTable(ctx context.Context, req *connect.Request[v1.ScheduleTableRequest]) (*connect.Response[v1.ScheduleTableResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	var every *int64
	if req.Msg.EveryMinutes != nil {
		n := int64(*req.Msg.EveryMinutes)
		every = &n
	}
	s, err := h.refresher.Schedule(ctx, a, req.Msg.Name, nullInt(every))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ScheduleTableResponse{Schedule: scheduleToProto(s)}), nil
}

func (h *CatalogHandler) DeleteTable(ctx context.Context, req *connect.Request[v1.DeleteTableRequest]) (*connect.Response[v1.DeleteTableResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	dropped, err := h.catalog.Delete(ctx, a, req.Msg.Name, req.Msg.Cascade)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteTableResponse{Dropped: dropped}), nil
}

func (h *CatalogHandler) GetLineage(ctx context.Context, req *connect.Request[v1.GetLineageRequest]) (*connect.Response[v1.GetLineageResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	l, err := h.catalog.Lineage(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &v1.GetLineageResponse{Nodes: make([]*v1.LineageNode, len(l.Nodes)), Edges: make([]*v1.LineageEdge, len(l.Edges))}
	for i, n := range l.Nodes {
		p := &v1.LineageNode{
			Id: n.ID, Kind: n.Kind, Label: n.Label, Broken: n.Broken, Rows: n.Rows.Ptr(),
			Status: analysisStatusToProto(n.Status),
		}
		if n.Detail != "" {
			p.Detail = &n.Detail
		}
		out.Nodes[i] = p
	}
	for i, e := range l.Edges {
		out.Edges[i] = &v1.LineageEdge{From: e.From, To: e.To}
	}
	return connect.NewResponse(out), nil
}

func scheduleToProto(s entities.RefreshSchedule) *v1.RefreshSchedule {
	p := &v1.RefreshSchedule{LastAttemptAt: tsNull(s.AttemptAt), LastError: s.Error.Ptr()}
	if s.EveryMinutes.Valid {
		n := toInt32(s.EveryMinutes.Int64)
		p.EveryMinutes = &n
	}
	return p
}

func tableKindToProto(k analysis.Kind) v1.TableKind {
	switch k {
	case analysis.KindSource:
		return v1.TableKind_TABLE_KIND_SOURCE
	case analysis.KindAnalysis:
		return v1.TableKind_TABLE_KIND_ANALYSIS
	case analysis.KindView:
		return v1.TableKind_TABLE_KIND_VIEW
	case analysis.KindTable:
		return v1.TableKind_TABLE_KIND_TABLE
	}
	return v1.TableKind_TABLE_KIND_UNSPECIFIED
}
