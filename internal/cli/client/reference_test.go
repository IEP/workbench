package client

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func (s fakeCatalog) GetReferenceRows(_ context.Context, req *connect.Request[v1.GetReferenceRowsRequest]) (*connect.Response[v1.GetReferenceRowsResponse], error) {
	s.f.record("GetReferenceRows", req.Header(), req.Msg)
	v := "10.0"
	return connect.NewResponse(&v1.GetReferenceRowsResponse{
		Columns: []*v1.ReferenceColumn{{Name: "region", Type: "VARCHAR"}, {Name: "target", Type: "DOUBLE"}},
		Rows:    []*v1.ReferenceRow{{Key: 3, Values: []*v1.ReferenceValue{{Value: new("north")}, {Value: &v}}}},
	}), nil
}

func (s fakeCatalog) EditReferenceTable(_ context.Context, req *connect.Request[v1.EditReferenceTableRequest]) (*connect.Response[v1.EditReferenceTableResponse], error) {
	s.f.record("EditReferenceTable", req.Header(), req.Msg)
	if set := req.Msg.Ops[0].GetSet(); set != nil && set.GetNewValue() == "lots" {
		return connect.NewResponse(&v1.EditReferenceTableResponse{Errors: []*v1.ReferenceOpError{{Column: "target", Message: "'lots' isn't a valid DOUBLE"}}}), nil
	}
	return connect.NewResponse(&v1.EditReferenceTableResponse{Edits: []*v1.ReferenceEdit{
		{Id: 9, Kind: "set", RowKey: 3, Column: "target", OldValue: new("10.0"), NewValue: new("12.5"), Author: new("ann")},
	}}), nil
}

func TestTablesSetChecksTheValueItRead(t *testing.T) {
	f, srv := newFakeServer(t)
	out, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "set", "targets", "3", "target", "12.5")
	if err != nil {
		t.Fatal(err)
	}
	set := f.request("EditReferenceTable").(*v1.EditReferenceTableRequest).Ops[0].GetSet()
	if set.Key != 3 || set.Column != "target" || set.GetOldValue() != "10.0" || set.GetNewValue() != "12.5" {
		t.Errorf("request %v", set)
	}
	if !strings.Contains(out, `row 3 target: "10.0" → "12.5"`) || !strings.Contains(out, "ann") {
		t.Errorf("output %q", out)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "set", "targets", "3", "target", "--null", "--expect-null"); err != nil {
		t.Fatal(err)
	}
	if set := f.request("EditReferenceTable").(*v1.EditReferenceTableRequest).Ops[0].GetSet(); set.OldValue != nil || set.NewValue != nil {
		t.Errorf("null request %v", set)
	}
	_, _, err = runCLI(t, srv, "", "-w", "sales", "tables", "set", "targets", "3", "target", "lots", "--expect", "10.0")
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") || !strings.Contains(err.Error(), "valid DOUBLE") {
		t.Errorf("type error: %v", err)
	}
}

func TestTablesAddRowAndRemoveRows(t *testing.T) {
	f, srv := newFakeServer(t)
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "add-row", "aliases", "alias=UK", "code=GBR"); err != nil {
		t.Fatal(err)
	}
	ins := f.request("EditReferenceTable").(*v1.EditReferenceTableRequest).Ops[0].GetInsert()
	if ins.Values["alias"].GetValue() != "UK" || ins.Values["code"].GetValue() != "GBR" {
		t.Errorf("insert %v", ins)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "remove-rows", "aliases", "4", "7"); err != nil {
		t.Fatal(err)
	}
	ops := f.request("EditReferenceTable").(*v1.EditReferenceTableRequest).Ops
	if len(ops) != 2 || ops[0].GetDelete().Key != 4 || ops[1].GetDelete().Key != 7 {
		t.Errorf("deletes %v", ops)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "remove-rows", "aliases", "x"); err == nil {
		t.Error("a key that isn't a number was sent")
	}
}
