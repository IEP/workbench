package rpc

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/checks"
	"github.com/IEP/workbench/internal/domain/entities"
)

// CheckHandler serves CheckService: data checks, their runs and the alert webhook.
type CheckHandler struct {
	access *Access
	checks *checks.Service
}

var _ workbenchv1connect.CheckServiceHandler = (*CheckHandler)(nil)

// NewCheckHandler builds the handler.
func NewCheckHandler(access *Access, checks *checks.Service) *CheckHandler {
	return &CheckHandler{access: access, checks: checks}
}

func (h *CheckHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewCheckServiceHandler(h, opts...)
}

func (h *CheckHandler) ListChecks(ctx context.Context, req *connect.Request[v1.ListChecksRequest]) (*connect.Response[v1.ListChecksResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	list, err := h.checks.List(ctx, a, req.Msg.Table)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ListChecksResponse{Checks: checksToProto(list)}), nil
}

func (h *CheckHandler) AddCheck(ctx context.Context, req *connect.Request[v1.AddCheckRequest]) (*connect.Response[v1.AddCheckResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	c, err := h.checks.Add(ctx, a, checkFromProto(req.Msg.Check))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AddCheckResponse{Check: checkToProto(c)}), nil
}

func (h *CheckHandler) UpdateCheck(ctx context.Context, req *connect.Request[v1.UpdateCheckRequest]) (*connect.Response[v1.UpdateCheckResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	c, err := h.checks.Update(ctx, a, req.Msg.Id, checkFromProto(req.Msg.Check))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateCheckResponse{Check: checkToProto(c)}), nil
}

func (h *CheckHandler) RemoveCheck(ctx context.Context, req *connect.Request[v1.RemoveCheckRequest]) (*connect.Response[v1.RemoveCheckResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.checks.Remove(ctx, a, req.Msg.Id); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RemoveCheckResponse{}), nil
}

func (h *CheckHandler) RunChecks(ctx context.Context, req *connect.Request[v1.RunChecksRequest]) (*connect.Response[v1.RunChecksResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	list, err := h.checks.Run(ctx, a, req.Msg.Table, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RunChecksResponse{Checks: checksToProto(list), Summary: checks.Summarize(list)}), nil
}

func (h *CheckHandler) ListCheckRuns(ctx context.Context, req *connect.Request[v1.ListCheckRunsRequest]) (*connect.Response[v1.ListCheckRunsResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	runs, err := h.checks.Runs(ctx, a, req.Msg.CheckId, int(req.Msg.Limit))
	if err != nil {
		return nil, err
	}
	out := &v1.ListCheckRunsResponse{Runs: make([]*v1.CheckRun, len(runs))}
	for i, r := range runs {
		out.Runs[i] = &v1.CheckRun{Id: r.ID, Trigger: string(r.Trigger), Result: checkResultToProto(r.CheckResult)}
	}
	return connect.NewResponse(out), nil
}

func (h *CheckHandler) GetCheckWebhook(ctx context.Context, req *connect.Request[v1.GetCheckWebhookRequest]) (*connect.Response[v1.GetCheckWebhookResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	w, ok, err := h.checks.Webhook(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &v1.GetCheckWebhookResponse{}
	if ok {
		out.Webhook = webhookToProto(w)
	}
	return connect.NewResponse(out), nil
}

func (h *CheckHandler) SetCheckWebhook(ctx context.Context, req *connect.Request[v1.SetCheckWebhookRequest]) (*connect.Response[v1.SetCheckWebhookResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	w, ok, err := h.checks.SetWebhook(ctx, a, req.Msg.Url, req.Msg.GetSecret(), req.Msg.Secret == nil)
	if err != nil {
		return nil, err
	}
	out := &v1.SetCheckWebhookResponse{}
	if ok {
		out.Webhook = webhookToProto(w)
	}
	return connect.NewResponse(out), nil
}

func (h *CheckHandler) TestCheckWebhook(ctx context.Context, req *connect.Request[v1.TestCheckWebhookRequest]) (*connect.Response[v1.TestCheckWebhookResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	w, err := h.checks.TestWebhook(ctx, a)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.TestCheckWebhookResponse{Webhook: webhookToProto(w)}), nil
}

func checkFromProto(p *v1.CheckDefinition) entities.DataCheck {
	if p == nil {
		return entities.DataCheck{}
	}
	return entities.DataCheck{
		Table: p.Table, Kind: entities.CheckKind(p.Kind), Severity: entities.CheckSeverity(p.Severity),
		Params: entities.CheckParams{
			Columns: p.Columns, Values: p.Values, MinRows: nullInt(p.MinRows), MaxRows: nullInt(p.MaxRows),
			MaxAgeMinutes: nullInt(p.MaxAgeMinutes), SQL: p.Sql,
		},
	}
}

func checkToProto(c entities.DataCheck) *v1.DataCheck {
	p := c.Params
	out := &v1.DataCheck{
		Id: c.ID, Description: checks.Describe(c), CreatedAt: ts(c.CreatedAt), UpdatedAt: ts(c.UpdatedAt),
		Definition: &v1.CheckDefinition{
			Table: c.Table, Kind: string(c.Kind), Columns: p.Columns, Values: p.Values, MinRows: p.MinRows.Ptr(),
			MaxRows: p.MaxRows.Ptr(), MaxAgeMinutes: p.MaxAgeMinutes.Ptr(), Sql: p.SQL, Severity: string(c.Severity),
		},
	}
	if c.Latest.Status != "" {
		out.Latest = checkResultToProto(c.Latest)
	}
	return out
}

func checksToProto(list []entities.DataCheck) []*v1.DataCheck {
	out := make([]*v1.DataCheck, len(list))
	for i, c := range list {
		out[i] = checkToProto(c)
	}
	return out
}

func checkResultToProto(r entities.CheckResult) *v1.CheckResult {
	return &v1.CheckResult{
		Status: string(r.Status), RanAt: ts(r.RanAt), FailingRows: r.FailingRows.Ptr(), Observed: r.Observed.Ptr(),
		Sample: r.Sample, Error: r.Error.Ptr(), DurationMs: r.Duration.Milliseconds(),
	}
}

func webhookToProto(w entities.CheckWebhook) *v1.CheckWebhook {
	out := &v1.CheckWebhook{
		Url: w.URL, HasSecret: w.Secret != "", UpdatedAt: ts(w.UpdatedAt), DeliveredAt: tsNull(w.DeliveredAt),
		DeliveryError: w.DeliveryError.Ptr(),
	}
	if w.DeliveryStatus.Valid {
		s := toInt32(w.DeliveryStatus.Int64)
		out.DeliveryStatus = &s
	}
	return out
}
