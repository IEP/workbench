package rpc

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/cube"
)

// CubeHandler serves CubeService: cubes defined in YAML, and queries over them compiled to SQL.
type CubeHandler struct {
	access *Access
	cubes  *cube.Service
}

var _ workbenchv1connect.CubeServiceHandler = (*CubeHandler)(nil)

// NewCubeHandler returns the handler: viewers read and query cubes, editors change them.
func NewCubeHandler(access *Access, cubes *cube.Service) *CubeHandler {
	return &CubeHandler{access: access, cubes: cubes}
}

func (h *CubeHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewCubeServiceHandler(h, opts...)
}

func (h *CubeHandler) ListCubes(ctx context.Context, req *connect.Request[v1.ListCubesRequest]) (*connect.Response[v1.ListCubesResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	all, err := h.cubes.List(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &v1.ListCubesResponse{Cubes: make([]*v1.Cube, len(all))}
	for i, in := range all {
		out.Cubes[i] = cubeToProto(in)
	}
	return connect.NewResponse(out), nil
}

func (h *CubeHandler) GetCube(ctx context.Context, req *connect.Request[v1.GetCubeRequest]) (*connect.Response[v1.GetCubeResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	in, err := h.cubes.Get(ctx, a, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetCubeResponse{Cube: cubeToProto(in)}), nil
}

func (h *CubeHandler) ValidateCube(ctx context.Context, req *connect.Request[v1.ValidateCubeRequest]) (*connect.Response[v1.ValidateCubeResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	v, err := h.cubes.Validate(ctx, a, req.Msg.Yaml, req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	out := &v1.ValidateCubeResponse{Problems: problemsToProto(v.Problems)}
	if v.Model.Name != "" {
		out.Cube = cubeToProto(cube.Info{Model: v.Model})
		out.Cube.Yaml = req.Msg.Yaml
		out.Cube.DependsOn = v.DependsOn
	}
	return connect.NewResponse(out), nil
}

func (h *CubeHandler) CreateCube(ctx context.Context, req *connect.Request[v1.CreateCubeRequest]) (*connect.Response[v1.CreateCubeResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	saved, err := h.cubes.Create(ctx, a, req.Msg.Yaml)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateCubeResponse{Cube: cubeToProto(saved.Info), Warnings: saved.Warnings}), nil
}

func (h *CubeHandler) UpdateCube(ctx context.Context, req *connect.Request[v1.UpdateCubeRequest]) (*connect.Response[v1.UpdateCubeResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	saved, err := h.cubes.Update(ctx, a, req.Msg.Name, req.Msg.Yaml)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateCubeResponse{Cube: cubeToProto(saved.Info), Warnings: saved.Warnings}), nil
}

func (h *CubeHandler) DeleteCube(ctx context.Context, req *connect.Request[v1.DeleteCubeRequest]) (*connect.Response[v1.DeleteCubeResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	warnings, err := h.cubes.Delete(ctx, a, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteCubeResponse{Warnings: warnings}), nil
}

func (h *CubeHandler) RefreshPreAggregation(ctx context.Context, req *connect.Request[v1.RefreshPreAggregationRequest]) (*connect.Response[v1.RefreshPreAggregationResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	msg, err := h.cubes.Refresh(ctx, a, req.Msg.Cube, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	in, err := h.cubes.Get(ctx, a, req.Msg.Cube)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RefreshPreAggregationResponse{Message: msg, Cube: cubeToProto(in)}), nil
}

func (h *CubeHandler) CompileCubeQuery(ctx context.Context, req *connect.Request[v1.CompileCubeQueryRequest]) (*connect.Response[v1.CompileCubeQueryResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	var q cube.Query
	switch x := req.Msg.Query.(type) {
	case *v1.CompileCubeQueryRequest_CubeQuery:
		q = CubeQueryFromProto(x.CubeQuery)
	case *v1.CompileCubeQueryRequest_Json:
		if q, err = cube.ParseQuery(x.Json); err != nil {
			return nil, apperr.Invalid("%s", err)
		}
	default:
		return nil, apperr.Invalid("a query is required (cube_query or json)")
	}
	var c cube.Compiled
	if req.Msg.DraftYaml != nil {
		c, err = h.cubes.CompileDraft(ctx, a, req.Msg.GetDraftYaml(), q)
	} else {
		c, err = h.cubes.Compile(ctx, a, q)
	}
	if err != nil {
		return nil, err
	}
	out := &v1.CompileCubeQueryResponse{Sql: c.SQL, Params: c.Params, Json: q.JSON(), Notes: c.Notes}
	for _, col := range c.Columns {
		out.Columns = append(out.Columns, &v1.CubeColumn{Key: col.Key, Title: col.Title, Type: col.Type, Format: col.Format, Kind: col.Kind, Unit: col.Unit})
	}
	if c.PreAggregation != "" {
		out.PreAggregation = &c.PreAggregation
		if !c.RefreshedAt.IsZero() {
			out.RefreshedAt = ts(c.RefreshedAt)
		}
	}
	return connect.NewResponse(out), nil
}

// CubeQueryFromProto is a query from its API form.
func CubeQueryFromProto(m *v1.CubeQuery) cube.Query {
	q := cube.Query{Measures: m.GetMeasures(), Dimensions: m.GetDimensions(), Segments: m.GetSegments(), Limit: m.GetLimit()}
	for _, t := range m.GetTimeDimensions() {
		q.TimeDimensions = append(q.TimeDimensions, cube.TimeDimension{Dimension: t.Dimension, Granularity: t.Granularity, DateRange: t.DateRange})
	}
	for _, f := range m.GetFilters() {
		q.Filters = append(q.Filters, cube.Filter{Member: f.Member, Operator: f.Operator, Values: f.Values})
	}
	for _, o := range m.GetOrder() {
		q.Order = append(q.Order, cube.Order{Member: o.Member, Desc: o.Desc})
	}
	return q
}

func problemsToProto(ps cube.Problems) []*v1.CubeProblem {
	out := make([]*v1.CubeProblem, len(ps))
	for i, p := range ps {
		out[i] = &v1.CubeProblem{Line: toInt32(p.Line), Message: p.Message}
	}
	return out
}

func cubeToProto(in cube.Info) *v1.Cube {
	m := in.Model
	name := in.Cube.Name
	if name == "" {
		name = m.Name
	}
	p := &v1.Cube{
		Id: in.Cube.ID, Name: name, Title: cube.TitleOr(m.Title, name), Description: m.Description, Yaml: in.Cube.YAML,
		DependsOn: in.Cube.DependsOn, Problems: problemsToProto(in.Problems), Building: in.Building,
		BuildError: in.Cube.BuildError.Ptr(),
	}
	if !in.Cube.CreatedAt.IsZero() {
		p.CreatedAt, p.UpdatedAt = ts(in.Cube.CreatedAt), ts(in.Cube.UpdatedAt)
	}
	for _, d := range m.Dimensions {
		p.Dimensions = append(p.Dimensions, &v1.CubeMember{
			Name: name + "." + d.Name, Title: cube.TitleOr(d.Title, d.Name), Description: d.Description, Type: d.Type,
			Format: d.Format, PrimaryKey: d.PrimaryKey,
		})
	}
	for _, x := range m.Measures {
		p.Measures = append(p.Measures, &v1.CubeMember{
			Name: name + "." + x.Name, Title: cube.TitleOr(x.Title, x.Name), Description: x.Description, Type: x.Type, Format: x.Format,
			Unit: x.Unit, NonAdditive: cube.NonAdditive(&m, x.Name),
		})
	}
	for _, s := range m.Segments {
		p.Segments = append(p.Segments, &v1.CubeMember{Name: name + "." + s.Name, Title: cube.TitleOr(s.Title, s.Name), Description: s.Description})
	}
	for _, j := range m.Joins {
		p.Joins = append(p.Joins, j.Name)
	}
	if m.Panel.Defined() {
		p.Panel = &v1.CubePanel{EntityDimension: name + "." + cube.PanelEntity, YearDimension: name + "." + cube.PanelYear}
	}
	for _, pa := range m.PreAggregations {
		pp := &v1.PreAggregation{
			Name: pa.Name, Table: cube.RollupTable(name, pa.Name), Measures: pa.Measures, Dimensions: pa.Dimensions,
			TimeDimension: pa.TimeDimension, Granularity: pa.Granularity,
		}
		for _, r := range in.Rollups {
			if r.Name != pa.Name {
				continue
			}
			pp.Ready, pp.RefreshedAt = r.Ready, tsNull(r.RefreshedAt)
			if r.Schedule.EveryMinutes.Valid {
				n := toInt32(int(r.Schedule.EveryMinutes.Int64))
				pp.RefreshEveryMinutes = &n
			}
			pp.RefreshError = r.Schedule.Error.Ptr()
		}
		if pp.RefreshEveryMinutes == nil && pa.RefreshEveryMinutes > 0 {
			n := toInt32(pa.RefreshEveryMinutes)
			pp.RefreshEveryMinutes = &n
		}
		p.PreAggregations = append(p.PreAggregations, pp)
	}
	return p
}
