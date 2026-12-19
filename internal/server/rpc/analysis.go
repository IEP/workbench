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
	"github.com/IEP/workbench/internal/refresh"
)

// AnalysisHandler serves AnalysisService: saved queries materialized as views or tables.
type AnalysisHandler struct {
	access    *Access
	analyses  *analysis.Service
	cubes     domain.CubeRepo
	refresher *refresh.Refresher
}

var _ workbenchv1connect.AnalysisServiceHandler = (*AnalysisHandler)(nil)

// NewAnalysisHandler returns the handler: viewers read analyses, editors create and change them.
// A refresh goes through refresher, for the tables' checks.
func NewAnalysisHandler(access *Access, analyses *analysis.Service, cubes domain.CubeRepo, refresher *refresh.Refresher) *AnalysisHandler {
	return &AnalysisHandler{access: access, analyses: analyses, cubes: cubes, refresher: refresher}
}

func (h *AnalysisHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewAnalysisServiceHandler(h, opts...)
}

func (h *AnalysisHandler) ListAnalyses(ctx context.Context, req *connect.Request[v1.ListAnalysesRequest]) (*connect.Response[v1.ListAnalysesResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	all, err := h.analyses.List(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &v1.ListAnalysesResponse{Analyses: make([]*v1.Analysis, 0, len(all))}
	for _, x := range all {
		p, err := h.toProto(ctx, x, all, nil)
		if err != nil {
			return nil, err
		}
		out.Analyses = append(out.Analyses, p)
	}
	return connect.NewResponse(out), nil
}

func (h *AnalysisHandler) GetAnalysis(ctx context.Context, req *connect.Request[v1.GetAnalysisRequest]) (*connect.Response[v1.GetAnalysisResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	var x entities.Analysis
	if req.Msg.AnalysisId != 0 {
		x, err = h.analyses.Get(ctx, a, req.Msg.AnalysisId)
	} else {
		x, err = h.analyses.ByName(ctx, a, req.Msg.Name)
	}
	if err != nil {
		return nil, err
	}
	p, err := h.describe(ctx, a, x, nil)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetAnalysisResponse{Analysis: p}), nil
}

func (h *AnalysisHandler) CreateAnalysis(ctx context.Context, req *connect.Request[v1.CreateAnalysisRequest]) (*connect.Response[v1.CreateAnalysisResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	x, err := h.analyses.Create(ctx, a, analysis.NewAnalysis{
		Name: req.Msg.Name, SQL: req.Msg.Sql, Materialization: MaterializationFromProto(req.Msg.Materialization),
		CellID: nullInt(req.Msg.CellId),
	})
	if err != nil {
		return nil, err
	}
	p, err := h.describe(ctx, a, x.Analysis, x.Warnings)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateAnalysisResponse{Analysis: p}), nil
}

func (h *AnalysisHandler) UpdateAnalysis(ctx context.Context, req *connect.Request[v1.UpdateAnalysisRequest]) (*connect.Response[v1.UpdateAnalysisResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	mat := MaterializationFromProto(req.Msg.Materialization)
	var saved analysis.Saved
	if req.Msg.CellId != nil && req.Msg.Sql != nil {
		saved, err = h.analyses.UpdateFromCell(ctx, a, req.Msg.AnalysisId, *req.Msg.CellId, *req.Msg.Sql, mat)
	} else {
		saved, err = h.analyses.Update(ctx, a, req.Msg.AnalysisId, nullString(req.Msg.Sql), mat)
	}
	if err != nil {
		return nil, err
	}
	p, err := h.describe(ctx, a, saved.Analysis, saved.Warnings)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateAnalysisResponse{Analysis: p}), nil
}

func (h *AnalysisHandler) SetAnalysisStatus(ctx context.Context, req *connect.Request[v1.SetAnalysisStatusRequest]) (*connect.Response[v1.SetAnalysisStatusResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	status, err := analysisStatusFromProto(req.Msg.Status)
	if err != nil {
		return nil, err
	}
	x, err := h.analyses.SetStatus(ctx, a, req.Msg.AnalysisId, status, req.Msg.Note)
	if err != nil {
		return nil, err
	}
	p, err := h.describe(ctx, a, x, nil)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetAnalysisStatusResponse{Analysis: p}), nil
}

func (h *AnalysisHandler) RefreshAnalysis(ctx context.Context, req *connect.Request[v1.RefreshAnalysisRequest]) (*connect.Response[v1.RefreshAnalysisResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	x, err := h.analyses.Get(ctx, a, req.Msg.AnalysisId)
	if err != nil {
		return nil, err
	}
	if err := h.refresher.Guard(ctx, a, x.Name, func() error {
		x, err = h.analyses.Refresh(ctx, a, x.ID)
		return err
	}); err != nil {
		return nil, err
	}
	p, err := h.describe(ctx, a, x, nil)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RefreshAnalysisResponse{Analysis: p}), nil
}

func (h *AnalysisHandler) RenameAnalysis(ctx context.Context, req *connect.Request[v1.RenameAnalysisRequest]) (*connect.Response[v1.RenameAnalysisResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	x, err := h.analyses.Rename(ctx, a, req.Msg.AnalysisId, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	p, err := h.describe(ctx, a, x, nil)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RenameAnalysisResponse{Analysis: p}), nil
}

// describe maps one analysis, with the analyses using it.
func (h *AnalysisHandler) describe(ctx context.Context, a entities.WorkspaceAccess, x entities.Analysis, warnings []string) (*v1.Analysis, error) {
	all, err := h.analyses.List(ctx, a)
	if err != nil {
		return nil, err
	}
	return h.toProto(ctx, x, all, warnings)
}

func (h *AnalysisHandler) toProto(ctx context.Context, x entities.Analysis, all []entities.Analysis, warnings []string) (*v1.Analysis, error) {
	p := &v1.Analysis{
		Id: x.ID, Name: x.Name, Sql: x.SQL, Materialization: materializationToProto(x.Materialization), DependsOn: x.DependsOn,
		External: x.External, UsedBy: analysis.UsedBy(all, x.Name), CreatedAt: ts(x.CreatedAt), UpdatedAt: ts(x.UpdatedAt),
		RefreshedAt: tsNull(x.RefreshedAt), Warnings: warnings, Params: analysis.Params(x.SQL),
		Status: analysisStatusToProto(x.Trust.Status), StatusNote: x.Trust.Note.Ptr(), StatusBy: x.Trust.By.Ptr(),
		StatusAt: tsNull(x.Trust.At),
	}
	c, ok, err := h.analyses.LinkedCell(ctx, x.ID)
	if err != nil {
		return nil, err
	}
	if ok {
		p.CellId, p.NotebookId = &c.ID, &c.NotebookID
	}
	if x.CubeID.Valid {
		if cb, err := h.cubes.Get(ctx, x.WorkspaceID, x.CubeID.Int64); err == nil {
			p.Cube = &cb.Name
		}
	}
	return p, nil
}
