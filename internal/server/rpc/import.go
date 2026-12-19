package rpc

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"github.com/guregu/null/v6"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/ingest"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/ingest/tabular"
	"github.com/IEP/workbench/internal/registry"
)

// ImportHandler serves ImportService: drafts from remote sources, previews, commits and pastes. File
// uploads are a plain HTTP endpoint (see the server package).
type ImportHandler struct {
	access   *Access
	imports  *ingest.Service
	cubes    *cube.Service
	registry *registry.Service
}

var _ workbenchv1connect.ImportServiceHandler = (*ImportHandler)(nil)

// NewImportHandler returns the handler: every import method requires an editor. An import into a
// registry panel's table is checked against the entity registry.
func NewImportHandler(access *Access, imports *ingest.Service, cubes *cube.Service, reg *registry.Service) *ImportHandler {
	return &ImportHandler{access: access, imports: imports, cubes: cubes, registry: reg}
}

// registryWarnings say how many names of an imported table's entity columns the registry doesn't know,
// for each registry panel over it: the match report, run for the import. Best effort: the import is done.
func (h *ImportHandler) registryWarnings(ctx context.Context, a entities.WorkspaceAccess, table string) []string {
	cols, err := h.cubes.RegistryColumns(ctx, a, table)
	if err != nil {
		return nil
	}
	var out []string
	for _, col := range cols {
		rep, err := h.registry.Match(ctx, a, table, col, false)
		if err != nil || len(rep.Unmatched) == 0 {
			continue
		}
		names := make([]string, 0, 3)
		for _, u := range rep.Unmatched[:min(3, len(rep.Unmatched))] {
			names = append(names, "'"+u.Name+"'")
		}
		out = append(out, fmt.Sprintf("%d of %d names in %s.%s aren't in the entity registry (%s); they stay as written. See workbench entities match %s --column %s.",
			len(rep.Unmatched), rep.Names, rep.Table, rep.Column, strings.Join(names, ", "), rep.Table, rep.Column))
	}
	return out
}

func (h *ImportHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewImportServiceHandler(h, opts...)
}

func (h *ImportHandler) CreateRemoteImport(ctx context.Context, req *connect.Request[v1.CreateRemoteImportRequest]) (*connect.Response[v1.CreateRemoteImportResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if m.Spec == nil {
		return nil, apperr.Invalid("kind is required")
	}
	p, err := h.imports.CreateRemote(ctx, a, remote.Spec{
		Kind: m.Spec.Kind, URL: nullString(m.Spec.Url), Format: nullString(m.Spec.Format),
		ConnectionID: nullInt(m.Spec.ConnectionId), Schema: nullString(m.Spec.Schema), Table: nullString(m.Spec.Table),
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateRemoteImportResponse{Preview: PreviewToProto(p)}), nil
}

func (h *ImportHandler) PreviewImport(ctx context.Context, req *connect.Request[v1.PreviewImportRequest]) (*connect.Response[v1.PreviewImportResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	p, err := h.imports.Preview(ctx, a, m.DraftId, importOptionsFromProto(m.Options))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.PreviewImportResponse{Preview: PreviewToProto(p)}), nil
}

func (h *ImportHandler) CommitImport(ctx context.Context, req *connect.Request[v1.CommitImportRequest]) (*connect.Response[v1.CommitImportResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	choices := choicesFromProto(m.Columns)
	r, err := h.imports.Commit(ctx, a, m.DraftId, ingest.CommitRequest{
		Table: m.Table, Options: importOptionsFromProto(m.Options), Columns: choices, Replace: m.Replace,
	})
	if err != nil {
		return nil, err
	}
	r.Warnings = append(r.Warnings, h.registryWarnings(ctx, a, r.Source.TableName)...)
	return connect.NewResponse(&v1.CommitImportResponse{Source: SourceToProto(r.Source), Rows: r.Rows, Warnings: r.Warnings}), nil
}

func (h *ImportHandler) DiscardImport(ctx context.Context, req *connect.Request[v1.DiscardImportRequest]) (*connect.Response[v1.DiscardImportResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.imports.Discard(ctx, a, req.Msg.DraftId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DiscardImportResponse{}), nil
}

func (h *ImportHandler) PasteImport(ctx context.Context, req *connect.Request[v1.PasteImportRequest]) (*connect.Response[v1.PasteImportResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	r, err := h.imports.Paste(ctx, a, ingest.PasteRequest{
		Table: m.Table, Format: m.Format, Data: m.Data, Options: importOptionsFromProto(m.Options), Columns: choicesFromProto(m.Columns),
		Replace: m.Replace,
	})
	if err != nil {
		return nil, err
	}
	r.Warnings = append(r.Warnings, h.registryWarnings(ctx, a, r.Source.TableName)...)
	return connect.NewResponse(&v1.PasteImportResponse{Source: SourceToProto(r.Source), Rows: r.Rows, Warnings: r.Warnings}), nil
}

// ConnectionHandler serves ConnectionService: saved connections to databases and S3 for remote
// imports. Secrets go in but never come back out.
type ConnectionHandler struct {
	access      *Access
	connections *remote.Connections
}

var _ workbenchv1connect.ConnectionServiceHandler = (*ConnectionHandler)(nil)

// NewConnectionHandler returns the handler: every connection method requires an editor.
func NewConnectionHandler(access *Access, connections *remote.Connections) *ConnectionHandler {
	return &ConnectionHandler{access: access, connections: connections}
}

func (h *ConnectionHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewConnectionServiceHandler(h, opts...)
}

func (h *ConnectionHandler) ListConnections(ctx context.Context, req *connect.Request[v1.ListConnectionsRequest]) (*connect.Response[v1.ListConnectionsResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	cs, err := h.connections.List(ctx, a)
	if err != nil {
		return nil, err
	}
	out := make([]*v1.Connection, len(cs))
	for i, c := range cs {
		out[i] = connectionToProto(c)
	}
	return connect.NewResponse(&v1.ListConnectionsResponse{Connections: out}), nil
}

func (h *ConnectionHandler) CreateConnection(ctx context.Context, req *connect.Request[v1.CreateConnectionRequest]) (*connect.Response[v1.CreateConnectionResponse], error) {
	m := req.Msg
	a, err := h.access.Editor(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	port := null.Int{}
	if m.Port != nil {
		port = null.IntFrom(int64(*m.Port))
	}
	c, err := h.connections.Create(ctx, a, remote.NewConnection{
		Name: m.Name, Kind: m.Kind, Host: nullString(m.Host), Port: port, Database: nullString(m.Database),
		Schema: nullString(m.Schema), User: nullString(m.User), Password: nullString(m.Password),
		Endpoint: nullString(m.Endpoint), AccessKeyID: nullString(m.AccessKeyId), SecretAccessKey: nullString(m.SecretAccessKey),
		Region: nullString(m.Region),
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateConnectionResponse{Connection: connectionToProto(c)}), nil
}

func (h *ConnectionHandler) DeleteConnection(ctx context.Context, req *connect.Request[v1.DeleteConnectionRequest]) (*connect.Response[v1.DeleteConnectionResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	if err := h.connections.Delete(ctx, a, req.Msg.ConnectionId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteConnectionResponse{}), nil
}

func (h *ConnectionHandler) ListConnectionTables(ctx context.Context, req *connect.Request[v1.ListConnectionTablesRequest]) (*connect.Response[v1.ListConnectionTablesResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	ts, err := h.connections.Tables(ctx, a, req.Msg.ConnectionId)
	if err != nil {
		return nil, err
	}
	out := make([]*v1.TableRef, len(ts))
	for i, t := range ts {
		out[i] = &v1.TableRef{Schema: t.Schema, Name: t.Name, Type: t.Type.Ptr()}
	}
	return connect.NewResponse(&v1.ListConnectionTablesResponse{Tables: out}), nil
}

func choicesFromProto(cols []*v1.ColumnChoice) []tabular.Choice {
	choices := make([]tabular.Choice, len(cols))
	for i, c := range cols {
		choices[i] = tabular.Choice{Key: c.Key, Name: nullString(c.Name), Type: nullString(c.Type), Include: nullBool(c.Include)}
	}
	return choices
}
