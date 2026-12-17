package client

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
)

type fakeEntities struct {
	workbenchv1connect.UnimplementedEntityServiceHandler
	f *fakeServer
}

func (s fakeEntities) MatchEntities(_ context.Context, req *connect.Request[v1.MatchEntitiesRequest]) (*connect.Response[v1.MatchEntitiesResponse], error) {
	s.f.record("MatchEntities", req.Header(), req.Msg)
	out := &v1.MatchEntitiesResponse{
		Table: "ei_series", Column: "country", Names: 3, Matched: 1,
		Unmatched: []*v1.UnmatchedName{
			{Name: "Turkïye", Rows: 40, Suggestions: []*v1.EntitySuggestion{{Code: "TUR", Name: "Türkiye", By: "spelling"}}},
			{Name: "Total Asia Pacific", Rows: 30},
		},
	}
	if req.Msg.Add {
		out.Added = []*v1.AddedAlias{{Code: "TUR", Alias: "Turkïye"}}
	}
	return connect.NewResponse(out), nil
}

func (s fakeEntities) AddGroupMember(_ context.Context, req *connect.Request[v1.AddGroupMemberRequest]) (*connect.Response[v1.AddGroupMemberResponse], error) {
	s.f.record("AddGroupMember", req.Header(), req.Msg)
	return connect.NewResponse(&v1.AddGroupMemberResponse{}), nil
}

func (s fakeEntities) ImportEntities(_ context.Context, req *connect.Request[v1.ImportEntitiesRequest]) (*connect.Response[v1.ImportEntitiesResponse], error) {
	s.f.record("ImportEntities", req.Header(), req.Msg)
	return connect.NewResponse(&v1.ImportEntitiesResponse{Shape: "aliases", Added: &v1.EntityCounts{Aliases: 1}}), nil
}

func TestEntitiesMatch(t *testing.T) {
	f, srv := newFakeServer(t)
	out, _, err := runCLI(t, srv, "", "-w", "sales", "entities", "match", "ei_series", "--column", "country", "--add")
	if err != nil {
		t.Fatal(err)
	}
	if req := f.request("MatchEntities").(*v1.MatchEntitiesRequest); req.Table != "ei_series" || req.Column != "country" || !req.Add {
		t.Errorf("request %v", req)
	}
	for _, want := range []string{"1 of 3 names match", "Turkïye", "TUR Türkiye (spelling)", "Total Asia Pacific", `added alias "Turkïye" of TUR`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "entities", "match", "ei_series"); err == nil || !strings.Contains(err.Error(), "--column") {
		t.Errorf("no column: %v", err)
	}
}

func TestEntitiesJoinAndImport(t *testing.T) {
	f, srv := newFakeServer(t)
	out, _, err := runCLI(t, srv, "", "-w", "sales", "entities", "group", "join", "eu", "gbr", "--from", "1973", "--to", "2019")
	if err != nil {
		t.Fatal(err)
	}
	req := f.request("AddGroupMember").(*v1.AddGroupMemberRequest)
	if req.Group != "eu" || req.Code != "gbr" || req.GetFromYear() != 1973 || req.GetToYear() != 2019 {
		t.Errorf("request %v", req)
	}
	if !strings.Contains(out, "GBR is in eu 1973–2019") {
		t.Errorf("output %q", out)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "entities", "group", "join", "sea6", "IDN"); err != nil {
		t.Fatal(err)
	}
	if req := f.request("AddGroupMember").(*v1.AddGroupMemberRequest); req.FromYear != nil || req.ToYear != nil {
		t.Errorf("open span %v", req)
	}
	out, _, err = runCLI(t, srv, "code,alias\nVNM,Viet Nam\n", "-w", "sales", "entities", "import", "-")
	if err != nil {
		t.Fatal(err)
	}
	if f.request("ImportEntities").(*v1.ImportEntitiesRequest).Csv != "code,alias\nVNM,Viet Nam\n" || !strings.Contains(out, "imported aliases: 0 entities, 1 aliases") {
		t.Errorf("import output %q", out)
	}
}
