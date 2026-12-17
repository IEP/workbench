package rpc

import (
	"context"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/live"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/query"
)

// QueryHandler serves QueryService: running, exporting, estimating and cancelling SQL, streamed as
// the rows arrive.
type QueryHandler struct {
	access  *Access
	queries *query.Service
	chains  *notebook.Chains
	hub     *live.Hub
}

var _ workbenchv1connect.QueryServiceHandler = (*QueryHandler)(nil)

// NewQueryHandler returns the handler: any workspace member (viewer or above) may run, export,
// estimate and cancel queries. SQL sent with its cell gets the cells it reads compiled in (chains).
func NewQueryHandler(access *Access, queries *query.Service, chains *notebook.Chains, hub *live.Hub) *QueryHandler {
	return &QueryHandler{access: access, queries: queries, chains: chains, hub: hub}
}

// cellSQL is the statement to run for sql sent from a cell: with the cells it reads as CTEs. The
// compiled text is what results are kept under, so a change to a cell read makes the kept result stale.
func (h *QueryHandler) cellSQL(ctx context.Context, a entities.WorkspaceAccess, cellID *int64, sql string) (string, error) {
	if cellID == nil {
		return sql, nil
	}
	return h.chains.Compile(ctx, a, *cellID, sql)
}

func (h *QueryHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewQueryServiceHandler(h, opts...)
}

// streamSink sends a result as it arrives: the header first, then a message per batch of rows.
type streamSink struct {
	stream *connect.ServerStream[v1.RunQueryResponse]
}

func (s streamSink) Header(queryID string, columns, types []string) error {
	return s.stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Header{
		Header: &v1.ResultHeader{QueryId: queryID, Columns: columns, Types: types},
	}})
}

func (s streamSink) Rows(rows []string) error {
	// Send marshals before it returns, so the batch can go out as it is.
	return s.stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Rows{Rows: &v1.RowBatch{JsonRows: rows}}})
}

func (h *QueryHandler) RunQuery(ctx context.Context, req *connect.Request[v1.RunQueryRequest], stream *connect.ServerStream[v1.RunQueryResponse]) error {
	m := req.Msg
	a, err := h.access.Viewer(ctx, m.WorkspaceId)
	if err != nil {
		return err
	}
	origin := ""
	if m.CellId != nil {
		origin = fmt.Sprintf("cell=%d", *m.CellId)
	}
	sql, err := h.cellSQL(ctx, a, m.CellId, m.Sql)
	if err != nil {
		return err
	}
	out, err := h.queries.Stream(ctx, a, query.Run{
		SQL: sql, Limit: m.GetLimit(), QueryID: m.GetQueryId(), Origin: origin, Params: m.Params,
		Store: m.CellId != nil, CachedOnly: m.CachedOnly,
	}, streamSink{stream: stream})
	if err != nil {
		return err
	}
	if out.Failed {
		return stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Error{Error: &v1.StreamError{Message: out.Error, Code: out.Code}}})
	}
	if m.CellId != nil && !m.CachedOnly {
		// The cell's result is kept: pages showing the cell can fetch it (writes are published as data).
		h.hub.Publish(live.Change{
			WorkspaceID: m.WorkspaceId, Topics: []live.Topic{live.Results}, CellID: *m.CellId,
			Origin: cleanOrigin(req.Header().Get(ClientHeader)),
		})
	}
	done := &v1.ResultDone{Rows: out.Rows, Truncated: out.Truncated}
	if out.CachedAt.Valid {
		done.CachedAt = timestamppb.New(out.CachedAt.Time)
	}
	return stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Done{Done: done}})
}

func (h *QueryHandler) ExportQuery(ctx context.Context, req *connect.Request[v1.ExportQueryRequest], stream *connect.ServerStream[v1.ExportQueryResponse]) error {
	m := req.Msg
	a, err := h.access.Viewer(ctx, m.WorkspaceId)
	if err != nil {
		return err
	}
	f, err := query.ParseExportFormat(m.Format)
	if err != nil {
		return err
	}
	sql, err := h.cellSQL(ctx, a, m.CellId, m.Sql)
	if err != nil {
		return err
	}
	filename := query.ExportFilename(m.GetFilename(), f)
	start := func(queryID string) error {
		return stream.Send(&v1.ExportQueryResponse{Event: &v1.ExportQueryResponse_Header{
			Header: &v1.ExportHeader{Filename: filename, ContentType: f.ContentType, QueryId: queryID},
		}})
	}
	return h.queries.Export(ctx, a, sql, f, m.GetQueryId(), m.Params, start, chunkWriter{stream})
}

// chunkWriter sends each write as one chunk message.
type chunkWriter struct {
	stream *connect.ServerStream[v1.ExportQueryResponse]
}

func (w chunkWriter) Write(p []byte) (int, error) {
	chunk := make([]byte, len(p))
	copy(chunk, p)
	if err := w.stream.Send(&v1.ExportQueryResponse{Event: &v1.ExportQueryResponse_Chunk{Chunk: chunk}}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (h *QueryHandler) EstimateQuery(ctx context.Context, req *connect.Request[v1.EstimateQueryRequest]) (*connect.Response[v1.EstimateQueryResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	sql, err := h.cellSQL(ctx, a, req.Msg.CellId, req.Msg.Sql)
	if err != nil {
		return nil, err
	}
	e, err := h.queries.Estimate(ctx, a, sql, req.Msg.Params)
	if err != nil {
		return nil, err
	}
	out := &v1.EstimateQueryResponse{Known: e.Known, Rows: e.Rows, Large: e.Large}
	if e.Note != "" {
		out.Note = &e.Note
	}
	for _, t := range e.Tables {
		out.Tables = append(out.Tables, &v1.TableEstimate{Table: t.Table, Rows: t.Rows})
	}
	return connect.NewResponse(out), nil
}

func (h *QueryHandler) CheckQuery(ctx context.Context, req *connect.Request[v1.CheckQueryRequest]) (*connect.Response[v1.CheckQueryResponse], error) {
	m := req.Msg
	a, err := h.access.Viewer(ctx, m.WorkspaceId)
	if err != nil {
		return nil, err
	}
	var problems []query.Problem
	sql, shadowed := m.Sql, []notebook.Shadowed(nil)
	if m.CellId != nil {
		sql, shadowed, err = h.chains.CompileShadowed(ctx, a, *m.CellId, m.Sql)
	}
	if ae, ok := apperr.As(err); ok && ae.Kind == apperr.KindInvalid {
		// The cells it reads can't be compiled in (a cell below, a name two cells have…).
		problems = []query.Problem{query.RefusalProblem(ae)}
	} else if err != nil {
		return nil, err
	} else if problems, err = h.queries.Check(ctx, a, sql, m.Sql); err != nil {
		return nil, err
	}
	// A cell named like a table the SQL reads isn't read: said, though it runs.
	problems = append(problems, notebook.ShadowedProblems(m.Sql, shadowed)...)
	out := &v1.CheckQueryResponse{Problems: make([]*v1.QueryProblem, len(problems))}
	for i, p := range problems {
		qp := &v1.QueryProblem{Kind: p.Kind, Message: p.Message, Length: toInt32(p.Length)}
		if p.Line.Valid {
			line, col := toInt32(p.Line.Int64), toInt32(p.Column.Int64)
			qp.Line, qp.Column = &line, &col
		}
		out.Problems[i] = qp
	}
	return connect.NewResponse(out), nil
}

func (h *QueryHandler) CancelQuery(ctx context.Context, req *connect.Request[v1.CancelQueryRequest]) (*connect.Response[v1.CancelQueryResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	h.queries.Cancel(a, req.Msg.QueryId)
	return connect.NewResponse(&v1.CancelQueryResponse{}), nil
}
