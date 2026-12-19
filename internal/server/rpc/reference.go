package rpc

import (
	"context"

	"connectrpc.com/connect"
	"github.com/guregu/null/v6"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/ingest/tabular"
	"github.com/IEP/workbench/internal/reference"
)

func (h *CatalogHandler) SetTableEditable(ctx context.Context, req *connect.Request[v1.SetTableEditableRequest]) (*connect.Response[v1.SetTableEditableResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	var t analysis.Table
	if req.Msg.Editable {
		t, err = h.refs.Mark(ctx, a, req.Msg.Name)
	} else {
		t, err = h.refs.Unmark(ctx, a, req.Msg.Name)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetTableEditableResponse{Table: tableDetailToProto(t)}), nil
}

func (h *CatalogHandler) CreateReferenceTable(ctx context.Context, req *connect.Request[v1.CreateReferenceTableRequest]) (*connect.Response[v1.CreateReferenceTableResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	cols := make([]reference.Column, len(req.Msg.Columns))
	for i, c := range req.Msg.Columns {
		cols[i] = reference.Column{Name: c.Name, Type: c.Type}
	}
	t, err := h.refs.Create(ctx, a, req.Msg.Name, cols)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateReferenceTableResponse{Table: tableDetailToProto(t)}), nil
}

func (h *CatalogHandler) GetReferenceRows(ctx context.Context, req *connect.Request[v1.GetReferenceRowsRequest]) (*connect.Response[v1.GetReferenceRowsResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	g, err := h.refs.Rows(ctx, a, req.Msg.Name)
	if err != nil {
		return nil, err
	}
	out := &v1.GetReferenceRowsResponse{
		Columns: make([]*v1.ReferenceColumn, len(g.Columns)), Rows: make([]*v1.ReferenceRow, len(g.Rows)),
		MaxRows: reference.MaxRows, ColumnTypes: tabular.TypeChoices(),
	}
	for i, c := range g.Columns {
		out.Columns[i] = &v1.ReferenceColumn{Name: c.Name, Type: c.Type}
	}
	for i, r := range g.Rows {
		row := &v1.ReferenceRow{Key: r.Key, Values: make([]*v1.ReferenceValue, len(r.Values))}
		for j, v := range r.Values {
			row.Values[j] = &v1.ReferenceValue{Value: v.Ptr()}
		}
		out.Rows[i] = row
	}
	return connect.NewResponse(out), nil
}

func (h *CatalogHandler) EditReferenceTable(ctx context.Context, req *connect.Request[v1.EditReferenceTableRequest]) (*connect.Response[v1.EditReferenceTableResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	ops := make([]reference.Op, len(req.Msg.Ops))
	for i, op := range req.Msg.Ops {
		switch o := op.Op.(type) {
		case *v1.ReferenceOp_Set:
			ops[i] = reference.Op{
				Kind: reference.OpSet, Key: o.Set.Key, Column: o.Set.Column,
				Old: null.StringFromPtr(o.Set.OldValue), New: null.StringFromPtr(o.Set.NewValue),
			}
		case *v1.ReferenceOp_Insert:
			ops[i] = reference.Op{Kind: reference.OpInsert, Values: valuesFromProto(o.Insert.Values)}
		case *v1.ReferenceOp_Delete:
			ops[i] = reference.Op{Kind: reference.OpDelete, Key: o.Delete.Key}
		}
	}
	res, err := h.refs.Apply(ctx, a, req.Msg.Name, ops)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.EditReferenceTableResponse{
		Errors: opErrorsToProto(res.Errors), InsertedKeys: res.Inserted, Edits: h.editsToProto(ctx, res.Edits),
	}), nil
}

func (h *CatalogHandler) AddReferenceColumn(ctx context.Context, req *connect.Request[v1.AddReferenceColumnRequest]) (*connect.Response[v1.AddReferenceColumnResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	c := req.Msg.Column
	if c == nil {
		c = &v1.ReferenceColumn{}
	}
	t, err := h.refs.AddColumn(ctx, a, req.Msg.Name, c.Name, c.Type)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AddReferenceColumnResponse{Table: tableDetailToProto(t)}), nil
}

func (h *CatalogHandler) ListReferenceEdits(ctx context.Context, req *connect.Request[v1.ListReferenceEditsRequest]) (*connect.Response[v1.ListReferenceEditsResponse], error) {
	a, err := h.access.Viewer(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	edits, err := h.refs.History(ctx, a, req.Msg.Name, int(req.Msg.Limit))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ListReferenceEditsResponse{Edits: h.editsToProto(ctx, edits)}), nil
}

func (h *CatalogHandler) RevertReferenceEdit(ctx context.Context, req *connect.Request[v1.RevertReferenceEditRequest]) (*connect.Response[v1.RevertReferenceEditResponse], error) {
	a, err := h.access.Editor(ctx, req.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	res, err := h.refs.Revert(ctx, a, req.Msg.Name, req.Msg.EditId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RevertReferenceEditResponse{Errors: opErrorsToProto(res.Errors), Edits: h.editsToProto(ctx, res.Edits)}), nil
}

func valuesFromProto(m map[string]*v1.ReferenceValue) map[string]null.String {
	out := make(map[string]null.String, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = null.StringFromPtr(v.Value)
		} else {
			out[k] = null.String{}
		}
	}
	return out
}

func valuesToProto(m map[string]null.String) map[string]*v1.ReferenceValue {
	if m == nil {
		return nil
	}
	out := make(map[string]*v1.ReferenceValue, len(m))
	for k, v := range m {
		out[k] = &v1.ReferenceValue{Value: v.Ptr()}
	}
	return out
}

func opErrorsToProto(errs []reference.OpError) []*v1.ReferenceOpError {
	out := make([]*v1.ReferenceOpError, len(errs))
	for i, e := range errs {
		out[i] = &v1.ReferenceOpError{Op: toInt32(e.Op), Column: e.Column, Message: e.Message, Conflict: e.Conflict}
	}
	return out
}

func (h *CatalogHandler) editsToProto(ctx context.Context, edits []entities.ReferenceEdit) []*v1.ReferenceEdit {
	names := map[int64]string{}
	out := make([]*v1.ReferenceEdit, len(edits))
	for i, e := range edits {
		p := &v1.ReferenceEdit{
			Id: e.ID, Kind: string(e.Kind), RowKey: e.RowKey.Int64, Column: e.Column.String, OldValue: e.Old.Ptr(),
			NewValue: e.New.Ptr(), Row: valuesToProto(e.Row), Reverts: e.Reverts.Ptr(), EditedAt: ts(e.EditedAt),
		}
		if e.EditedBy.Valid {
			name, ok := names[e.EditedBy.Int64]
			if !ok {
				name = h.refs.Username(ctx, e.EditedBy.Int64)
				names[e.EditedBy.Int64] = name
			}
			if name != "" {
				p.Author = &name
			}
		}
		out[i] = p
	}
	return out
}
