package rpc

import (
	"context"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"github.com/guregu/null/v6"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/registry"
)

// EntityHandler serves EntityService: the workspace's entity registry.
type EntityHandler struct {
	access   *Access
	registry *registry.Service
}

var _ workbenchv1connect.EntityServiceHandler = (*EntityHandler)(nil)

// NewEntityHandler builds the handler.
func NewEntityHandler(access *Access, reg *registry.Service) *EntityHandler {
	return &EntityHandler{access: access, registry: reg}
}

// Mount registers the service's routes.
func (h *EntityHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewEntityServiceHandler(h, opts...)
}

// registryToProto nests aliases under their entity and members under their group.
func registryToProto(reg entities.EntityRegistry) *v1.GetEntityRegistryResponse {
	out := &v1.GetEntityRegistryResponse{Revision: reg.Revision, Entities: []*v1.Entity{}, Groups: []*v1.EntityGroup{}}
	byCode := map[string]*v1.Entity{}
	for _, e := range reg.Entities {
		p := &v1.Entity{Code: e.Code, Name: e.Name, Kind: string(e.Kind), Aliases: []*v1.EntityAlias{}}
		byCode[e.Code] = p
		out.Entities = append(out.Entities, p)
	}
	for _, a := range reg.Aliases {
		if p := byCode[a.Code]; p != nil {
			p.Aliases = append(p.Aliases, &v1.EntityAlias{Alias: a.Alias, Source: a.Source.Ptr()})
		}
	}
	byName := map[string]*v1.EntityGroup{}
	for _, g := range reg.Groups {
		p := &v1.EntityGroup{Name: g.Name, Title: g.Title, Members: []*v1.GroupMember{}}
		byName[g.Name] = p
		out.Groups = append(out.Groups, p)
	}
	for _, m := range reg.Members {
		if p := byName[m.Group]; p != nil {
			p.Members = append(p.Members, &v1.GroupMember{Code: m.Code, FromYear: yearToProto(m.From), ToYear: yearToProto(m.To)})
		}
	}
	return out
}

func yearToProto(y null.Int) *int32 {
	if !y.Valid {
		return nil
	}
	v := toInt32(y.Int64)
	return &v
}

func yearFromProto(y *int32) null.Int {
	if y == nil {
		return null.Int{}
	}
	return null.IntFrom(int64(*y))
}

func countsToProto(c registry.Counts) *v1.EntityCounts {
	return &v1.EntityCounts{
		Entities: toInt32(c.Entities), Aliases: toInt32(c.Aliases), Groups: toInt32(c.Groups), Members: toInt32(c.Members),
		Skipped: append([]string{}, c.Skipped...),
	}
}

func (h *EntityHandler) GetEntityRegistry(ctx context.Context, req *connect.Request[v1.GetEntityRegistryRequest]) (*connect.Response[v1.GetEntityRegistryResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	reg, err := h.registry.Registry(ctx, a)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(registryToProto(reg)), nil
}

func (h *EntityHandler) SeedEntities(ctx context.Context, req *connect.Request[v1.SeedEntitiesRequest]) (*connect.Response[v1.SeedEntitiesResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	c, err := h.registry.Seed(ctx, a)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SeedEntitiesResponse{Added: countsToProto(c)}), nil
}

func (h *EntityHandler) PutEntity(ctx context.Context, req *connect.Request[v1.PutEntityRequest]) (*connect.Response[v1.PutEntityResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	e, err := h.registry.PutEntity(ctx, a, req.Msg.Code, req.Msg.Name, req.Msg.Kind)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.PutEntityResponse{Entity: &v1.Entity{Code: e.Code, Name: e.Name, Kind: string(e.Kind), Aliases: []*v1.EntityAlias{}}}), nil
}

func (h *EntityHandler) DeleteEntity(ctx context.Context, req *connect.Request[v1.DeleteEntityRequest]) (*connect.Response[v1.DeleteEntityResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.registry.DeleteEntity(ctx, a, req.Msg.Code); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteEntityResponse{}), nil
}

func (h *EntityHandler) AddEntityAlias(ctx context.Context, req *connect.Request[v1.AddEntityAliasRequest]) (*connect.Response[v1.AddEntityAliasResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.registry.AddAlias(ctx, a, req.Msg.Code, req.Msg.Alias, req.Msg.GetSource()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AddEntityAliasResponse{}), nil
}

func (h *EntityHandler) DeleteEntityAlias(ctx context.Context, req *connect.Request[v1.DeleteEntityAliasRequest]) (*connect.Response[v1.DeleteEntityAliasResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.registry.DeleteAlias(ctx, a, req.Msg.Alias, req.Msg.GetSource()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteEntityAliasResponse{}), nil
}

func (h *EntityHandler) PutEntityGroup(ctx context.Context, req *connect.Request[v1.PutEntityGroupRequest]) (*connect.Response[v1.PutEntityGroupResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	g, err := h.registry.PutGroup(ctx, a, req.Msg.Name, req.Msg.Title)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.PutEntityGroupResponse{Group: &v1.EntityGroup{Name: g.Name, Title: g.Title, Members: []*v1.GroupMember{}}}), nil
}

func (h *EntityHandler) DeleteEntityGroup(ctx context.Context, req *connect.Request[v1.DeleteEntityGroupRequest]) (*connect.Response[v1.DeleteEntityGroupResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.registry.DeleteGroup(ctx, a, req.Msg.Name); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteEntityGroupResponse{}), nil
}

func (h *EntityHandler) AddGroupMember(ctx context.Context, req *connect.Request[v1.AddGroupMemberRequest]) (*connect.Response[v1.AddGroupMemberResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.registry.AddMember(ctx, a, req.Msg.Group, req.Msg.Code, yearFromProto(req.Msg.FromYear), yearFromProto(req.Msg.ToYear)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AddGroupMemberResponse{}), nil
}

func (h *EntityHandler) RemoveGroupMember(ctx context.Context, req *connect.Request[v1.RemoveGroupMemberRequest]) (*connect.Response[v1.RemoveGroupMemberResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.registry.RemoveMember(ctx, a, req.Msg.Group, req.Msg.Code); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RemoveGroupMemberResponse{}), nil
}

func (h *EntityHandler) ImportEntities(ctx context.Context, req *connect.Request[v1.ImportEntitiesRequest]) (*connect.Response[v1.ImportEntitiesResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	shape, c, err := h.registry.Import(ctx, a, strings.NewReader(req.Msg.Csv))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ImportEntitiesResponse{Shape: shape, Added: countsToProto(c)}), nil
}

func (h *EntityHandler) MatchEntities(ctx context.Context, req *connect.Request[v1.MatchEntitiesRequest]) (*connect.Response[v1.MatchEntitiesResponse], error) {
	var a entities.WorkspaceAccess
	var err error
	if req.Msg.Add {
		a, err = h.access.Editor(ctx, req.Msg.WorkspaceId)
	} else {
		a, err = h.access.Viewer(ctx, req.Msg.WorkspaceId)
	}
	if err != nil {
		return nil, err
	}
	rep, err := h.registry.Match(ctx, a, req.Msg.Table, req.Msg.Column, req.Msg.Add)
	if err != nil {
		return nil, err
	}
	out := &v1.MatchEntitiesResponse{
		Table: rep.Table, Column: rep.Column, Names: rep.Names, Matched: rep.Matched, Truncated: rep.Truncated,
		Unmatched: []*v1.UnmatchedName{}, Added: []*v1.AddedAlias{},
	}
	for _, u := range rep.Unmatched {
		p := &v1.UnmatchedName{Name: u.Name, Rows: u.Rows, Suggestions: []*v1.EntitySuggestion{}}
		for _, s := range u.Suggestions {
			p.Suggestions = append(p.Suggestions, &v1.EntitySuggestion{Code: s.Code, Name: s.Name, By: s.By})
		}
		out.Unmatched = append(out.Unmatched, p)
	}
	for _, x := range rep.Added {
		out.Added = append(out.Added, &v1.AddedAlias{Code: x.Code, Alias: x.Alias})
	}
	return connect.NewResponse(out), nil
}
