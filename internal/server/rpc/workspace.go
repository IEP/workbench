package rpc

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/live"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/workspace"
)

// WorkspaceHandler serves WorkspaceService: workspaces, their members and their tables.
type WorkspaceHandler struct {
	access     *Access
	workspaces *workspace.Service
	queries    *query.Service
	catalog    *analysis.Catalog
	hub        *live.Hub
	heartbeat  time.Duration // between watch-stream heartbeats (heartbeatEvery)
}

var _ workbenchv1connect.WorkspaceServiceHandler = (*WorkspaceHandler)(nil)

// NewWorkspaceHandler builds the handler; queries and catalog list the workspace's tables, hub
// streams its changes.
func NewWorkspaceHandler(access *Access, workspaces *workspace.Service, queries *query.Service, catalog *analysis.Catalog, hub *live.Hub) *WorkspaceHandler {
	return &WorkspaceHandler{access: access, workspaces: workspaces, queries: queries, catalog: catalog, hub: hub, heartbeat: heartbeatEvery}
}

func (h *WorkspaceHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewWorkspaceServiceHandler(h, opts...)
}

func (h *WorkspaceHandler) ListWorkspaces(ctx context.Context, _ *connect.Request[v1.ListWorkspacesRequest]) (*connect.Response[v1.ListWorkspacesResponse], error) {
	c, err := auth.RequireCaller(ctx)
	if err != nil {
		return nil, err
	}
	wss, err := h.workspaces.ListFor(ctx, c)
	if err != nil {
		return nil, err
	}
	out := &v1.ListWorkspacesResponse{}
	for _, w := range wss {
		out.Workspaces = append(out.Workspaces, workspaceToProto(w.Workspace, w.Role))
	}
	return connect.NewResponse(out), nil
}

func (h *WorkspaceHandler) CreateWorkspace(ctx context.Context, req *connect.Request[v1.CreateWorkspaceRequest]) (*connect.Response[v1.CreateWorkspaceResponse], error) {
	c, err := auth.RequireCaller(ctx)
	if err != nil {
		return nil, err
	}
	if c.RoleCap != 0 && !c.RoleCap.AtLeast(entities.RoleEditor) {
		return nil, apperr.Forbidden("This token's scope doesn't allow creating workspaces")
	}
	if c.WorkspaceID != 0 {
		return nil, apperr.Forbidden("This token is limited to one workspace")
	}
	ws, err := h.workspaces.CreateFor(ctx, c.UserID, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateWorkspaceResponse{Workspace: workspaceToProto(ws, entities.RoleOwner)}), nil
}

func (h *WorkspaceHandler) RenameWorkspace(ctx context.Context, req *connect.Request[v1.RenameWorkspaceRequest]) (*connect.Response[v1.RenameWorkspaceResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	ws, err := h.workspaces.Rename(ctx, a, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RenameWorkspaceResponse{Workspace: workspaceToProto(ws, a.Role)}), nil
}

func (h *WorkspaceHandler) DeleteWorkspace(ctx context.Context, req *connect.Request[v1.DeleteWorkspaceRequest]) (*connect.Response[v1.DeleteWorkspaceResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.workspaces.Delete(ctx, a); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteWorkspaceResponse{}), nil
}

func memberToProto(m entities.Member) *v1.Member {
	return &v1.Member{UserId: m.UserID, Username: m.Username, DisplayName: m.DisplayName, Role: roleToProto(m.Role)}
}

func (h *WorkspaceHandler) ListMembers(ctx context.Context, req *connect.Request[v1.ListMembersRequest]) (*connect.Response[v1.ListMembersResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	ms, err := h.workspaces.Members(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &v1.ListMembersResponse{}
	for _, m := range ms {
		out.Members = append(out.Members, memberToProto(m))
	}
	return connect.NewResponse(out), nil
}

func (h *WorkspaceHandler) AddMember(ctx context.Context, req *connect.Request[v1.AddMemberRequest]) (*connect.Response[v1.AddMemberResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	role, err := roleFromProto(req.Msg.Role)
	if err != nil {
		return nil, err
	}
	m, err := h.workspaces.AddMember(ctx, a, req.Msg.Username, role)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AddMemberResponse{Member: memberToProto(m)}), nil
}

func (h *WorkspaceHandler) SetMemberRole(ctx context.Context, req *connect.Request[v1.SetMemberRoleRequest]) (*connect.Response[v1.SetMemberRoleResponse], error) {
	a, err := h.access.Owner(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	role, err := roleFromProto(req.Msg.Role)
	if err != nil {
		return nil, err
	}
	m, err := h.workspaces.SetRole(ctx, a, req.Msg.UserId, role)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetMemberRoleResponse{Member: memberToProto(m)}), nil
}

func (h *WorkspaceHandler) RemoveMember(ctx context.Context, req *connect.Request[v1.RemoveMemberRequest]) (*connect.Response[v1.RemoveMemberResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.workspaces.RemoveMember(ctx, a, req.Msg.UserId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RemoveMemberResponse{}), nil
}

func (h *WorkspaceHandler) GetWorkspaceUsage(ctx context.Context, req *connect.Request[v1.GetWorkspaceUsageRequest]) (*connect.Response[v1.GetWorkspaceUsageResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	u, err := h.workspaces.Usage(ctx, a)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetWorkspaceUsageResponse{
		DatabaseBytes: u.DatabaseBytes, FilesBytes: u.FilesBytes, TempBytes: u.TempBytes, OtherBytes: u.OtherBytes,
		TotalBytes: u.TotalBytes(), MemoryBytes: u.MemoryBytes.Ptr(), MemoryLimitBytes: u.MemoryLimitBytes,
	}), nil
}

func (h *WorkspaceHandler) ListTables(ctx context.Context, req *connect.Request[v1.ListTablesRequest]) (*connect.Response[v1.ListTablesResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	tables, err := h.catalog.List(ctx, a)
	if err != nil {
		return nil, err
	}
	res := &v1.ListTablesResponse{}
	for _, tb := range tables {
		t := &v1.TableInfo{
			Name: tb.Name, Engine: tb.Engine, Kind: tableKindToProto(tb.Kind), Rows: tb.Rows.Ptr(),
			Columns: columnsToProto(tb.Columns), Description: tb.Description, System: tb.System,
		}
		if tb.Cube != "" {
			t.Cube = &tb.Cube
		}
		res.Tables = append(res.Tables, t)
	}
	return connect.NewResponse(res), nil
}
