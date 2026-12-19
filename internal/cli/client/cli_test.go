package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
)

// fakeServer records what the CLI sent and answers with canned data.
type fakeServer struct {
	mu          sync.Mutex
	headers     map[string]http.Header // last request headers by procedure name
	requests    map[string]any         // last request message by procedure name
	rows        []string
	exportFails bool
	started     chan struct{} // a slow query began
	canceled    chan struct{} // a slow query saw its client go away
}

func (f *fakeServer) record(name string, h http.Header, msg any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headers[name] = h.Clone()
	f.requests[name] = msg
}

func (f *fakeServer) header(name string) http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.headers[name]
}

func (f *fakeServer) request(name string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[name]
}

type fakeWorkspaces struct {
	workbenchv1connect.UnimplementedWorkspaceServiceHandler
	f *fakeServer
}

func (s fakeWorkspaces) ListWorkspaces(_ context.Context, req *connect.Request[v1.ListWorkspacesRequest]) (*connect.Response[v1.ListWorkspacesResponse], error) {
	s.f.record("ListWorkspaces", req.Header(), req.Msg)
	return connect.NewResponse(&v1.ListWorkspacesResponse{Workspaces: []*v1.Workspace{
		{Id: 7, Slug: "sales", Name: "Sales", Role: v1.Role_ROLE_EDITOR},
		{Id: 8, Slug: "ops", Name: "Ops", Role: v1.Role_ROLE_VIEWER},
	}}), nil
}

type fakeQuery struct {
	workbenchv1connect.UnimplementedQueryServiceHandler
	f *fakeServer
}

func (s fakeQuery) RunQuery(ctx context.Context, req *connect.Request[v1.RunQueryRequest], stream *connect.ServerStream[v1.RunQueryResponse]) error {
	s.f.record("RunQuery", req.Header(), req.Msg)
	if strings.Contains(req.Msg.Sql, "broken") {
		_ = stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Header{Header: &v1.ResultHeader{Columns: []string{"x"}}}})
		return stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Error{Error: &v1.StreamError{Message: "Table with name nope does not exist!", Code: "Catalog"}}})
	}
	if strings.Contains(req.Msg.Sql, "slow") {
		_ = stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Header{Header: &v1.ResultHeader{Columns: []string{"x"}}}})
		close(s.f.started)
		<-ctx.Done()
		close(s.f.canceled)
		return ctx.Err()
	}
	if strings.Contains(req.Msg.Sql, "cut") {
		return stream.Send(&v1.RunQueryResponse{Event: &v1.RunQueryResponse_Header{Header: &v1.ResultHeader{Columns: []string{"x"}}}})
	}
	msgs := []*v1.RunQueryResponse{
		{Event: &v1.RunQueryResponse_Header{Header: &v1.ResultHeader{Columns: []string{"id", "city"}, Types: []string{"UInt64", "String"}}}},
		{Event: &v1.RunQueryResponse_Rows{Rows: &v1.RowBatch{JsonRows: s.f.rows}}},
		{Event: &v1.RunQueryResponse_Done{Done: &v1.ResultDone{Rows: int64(len(s.f.rows)), Truncated: true}}},
	}
	for _, m := range msgs {
		if err := stream.Send(m); err != nil {
			return err
		}
	}
	return nil
}

func (s fakeQuery) CheckQuery(_ context.Context, req *connect.Request[v1.CheckQueryRequest]) (*connect.Response[v1.CheckQueryResponse], error) {
	s.f.record("CheckQuery", req.Header(), req.Msg)
	out := &v1.CheckQueryResponse{}
	if strings.Contains(req.Msg.Sql, "regoin") {
		line, col := int32(2), int32(8)
		out.Problems = []*v1.QueryProblem{{Kind: "Binder", Message: `Referenced column "regoin" not found`, Line: &line, Column: &col, Length: 6}}
	}
	if strings.Contains(req.Msg.Sql, "orders") {
		line, col := int32(1), int32(15)
		out.Problems = append(out.Problems, &v1.QueryProblem{Kind: "Warning", Message: "'orders' is a table: cell 41 (orders) above has the same name and isn't read (rename the cell to read it)", Line: &line, Column: &col, Length: 6})
	}
	return connect.NewResponse(out), nil
}

func (s fakeQuery) ExportQuery(_ context.Context, req *connect.Request[v1.ExportQueryRequest], stream *connect.ServerStream[v1.ExportQueryResponse]) error {
	s.f.record("ExportQuery", req.Header(), req.Msg)
	if err := stream.Send(&v1.ExportQueryResponse{Event: &v1.ExportQueryResponse_Header{Header: &v1.ExportHeader{Filename: "result." + req.Msg.Format}}}); err != nil {
		return err
	}
	if err := stream.Send(&v1.ExportQueryResponse{Event: &v1.ExportQueryResponse_Chunk{Chunk: []byte("id,city\n1,Berlin\n")}}); err != nil {
		return err
	}
	if s.f.exportFails {
		return connect.NewError(connect.CodeInternal, errors.New("connection lost"))
	}
	return nil
}

type fakeNotebooks struct {
	workbenchv1connect.UnimplementedNotebookServiceHandler
	f *fakeServer
}

func (s fakeNotebooks) notebook() *v1.GetNotebookResponse {
	return &v1.GetNotebookResponse{
		Notebook: &v1.Notebook{Id: 12, Title: "Revenue", Params: map[string]string{"country": "DE"}},
		Cells: []*v1.Cell{
			{Id: 40, Position: 0, Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: "Notes"},
			{Id: 41, Position: 1, Kind: v1.CellKind_CELL_KIND_SQL, Content: "SELECT {country:VARCHAR}"},
		},
	}
}

func (s fakeNotebooks) ListNotebooks(_ context.Context, req *connect.Request[v1.ListNotebooksRequest]) (*connect.Response[v1.ListNotebooksResponse], error) {
	s.f.record("ListNotebooks", req.Header(), req.Msg)
	folder, finance := int64(3), int64(3)
	return connect.NewResponse(&v1.ListNotebooksResponse{
		Notebooks: []*v1.Notebook{{Id: 12, Title: "Revenue", FolderId: &folder}, {Id: 13, Title: "Scratch"}},
		Folders: []*v1.Folder{
			{Id: 3, Name: "Finance"},
			{Id: 5, Name: "2026", ParentId: &finance},
			{Id: 6, Name: "Sales"},
			{Id: 7, Name: "2026", ParentId: func() *int64 { v := int64(6); return &v }()},
		},
	}), nil
}

func (s fakeNotebooks) GetNotebook(_ context.Context, req *connect.Request[v1.GetNotebookRequest]) (*connect.Response[v1.GetNotebookResponse], error) {
	s.f.record("GetNotebook", req.Header(), req.Msg)
	if req.Msg.NotebookId != 12 {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("notebook not found"))
	}
	return connect.NewResponse(s.notebook()), nil
}

func (s fakeNotebooks) CreateFolder(_ context.Context, req *connect.Request[v1.CreateFolderRequest]) (*connect.Response[v1.CreateFolderResponse], error) {
	s.f.record("CreateFolder", req.Header(), req.Msg)
	return connect.NewResponse(&v1.CreateFolderResponse{Folder: &v1.Folder{Id: 20, Name: req.Msg.Name, ParentId: req.Msg.ParentId}}), nil
}

func (s fakeNotebooks) MoveFolder(_ context.Context, req *connect.Request[v1.MoveFolderRequest]) (*connect.Response[v1.MoveFolderResponse], error) {
	s.f.record("MoveFolder", req.Header(), req.Msg)
	if req.Msg.GetParentId() == req.Msg.FolderId {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("a folder can't go inside itself"))
	}
	return connect.NewResponse(&v1.MoveFolderResponse{Folder: &v1.Folder{Id: req.Msg.FolderId, ParentId: req.Msg.ParentId}}), nil
}

func (s fakeNotebooks) UpdateNotebook(_ context.Context, req *connect.Request[v1.UpdateNotebookRequest]) (*connect.Response[v1.UpdateNotebookResponse], error) {
	s.f.record("UpdateNotebook", req.Header(), req.Msg)
	return connect.NewResponse(&v1.UpdateNotebookResponse{Notebook: &v1.Notebook{Id: 12, Title: req.Msg.GetTitle()}}), nil
}

func (s fakeNotebooks) UpdateCell(_ context.Context, req *connect.Request[v1.UpdateCellRequest]) (*connect.Response[v1.UpdateCellResponse], error) {
	s.f.record("UpdateCell", req.Header(), req.Msg)
	return connect.NewResponse(&v1.UpdateCellResponse{Cell: &v1.Cell{Id: req.Msg.CellId}}), nil
}

func (s fakeNotebooks) SetNotebookParam(_ context.Context, req *connect.Request[v1.SetNotebookParamRequest]) (*connect.Response[v1.SetNotebookParamResponse], error) {
	s.f.record("SetNotebookParam", req.Header(), req.Msg)
	return connect.NewResponse(&v1.SetNotebookParamResponse{Notebook: &v1.Notebook{Id: 12}}), nil
}

func (s fakeNotebooks) MoveNotebook(_ context.Context, req *connect.Request[v1.MoveNotebookRequest]) (*connect.Response[v1.MoveNotebookResponse], error) {
	s.f.record("MoveNotebook", req.Header(), req.Msg)
	return connect.NewResponse(&v1.MoveNotebookResponse{Notebook: &v1.Notebook{Id: 12}}), nil
}

func (s fakeNotebooks) GetCellDependencies(_ context.Context, req *connect.Request[v1.GetCellDependenciesRequest]) (*connect.Response[v1.GetCellDependenciesResponse], error) {
	s.f.record("GetCellDependencies", req.Header(), req.Msg)
	if req.Msg.NotebookId != 12 {
		return connect.NewResponse(&v1.GetCellDependenciesResponse{Cells: []*v1.CellDependencies{{CellId: 50}}}), nil
	}
	bad := "Cell 42 reads 'later', which is cell 43 (later) below it"
	return connect.NewResponse(&v1.GetCellDependenciesResponse{Cells: []*v1.CellDependencies{
		{CellId: 41, Conflicts: []*v1.CellNameConflict{{Name: "orders", Kind: "table", ReadBy: []int64{42}}}},
		{
			CellId: 42, Reads: []*v1.CellRead{{CellId: 41, Name: "by_country"}}, Error: &bad,
			Warnings: []string{"'orders' is a table: cell 41 (orders) above has the same name and isn't read (rename the cell to read it)"},
		},
	}}), nil
}

type fakeImports struct {
	workbenchv1connect.UnimplementedImportServiceHandler
	f *fakeServer
}

func (s fakeImports) CommitImport(_ context.Context, req *connect.Request[v1.CommitImportRequest]) (*connect.Response[v1.CommitImportResponse], error) {
	s.f.record("CommitImport", req.Header(), req.Msg)
	return connect.NewResponse(&v1.CommitImportResponse{Source: &v1.Source{Table: req.Msg.Table}, Rows: 2, Warnings: []string{"1 bad date"}}), nil
}

func (s fakeImports) PreviewImport(_ context.Context, req *connect.Request[v1.PreviewImportRequest]) (*connect.Response[v1.PreviewImportResponse], error) {
	s.f.record("PreviewImport", req.Header(), req.Msg)
	return connect.NewResponse(&v1.PreviewImportResponse{Preview: &v1.ImportPreview{
		DraftId: req.Msg.DraftId, Kind: "file", Format: "csv", SuggestedTable: "orders", Options: req.Msg.Options,
		Columns: []*v1.PreviewColumn{{Key: "id", Name: "id", Type: "VARCHAR", DetectedType: "BIGINT"}, {Key: "Notes", Name: "Notes", Type: "VARCHAR"}},
	}}), nil
}

func (s fakeImports) DiscardImport(_ context.Context, req *connect.Request[v1.DiscardImportRequest]) (*connect.Response[v1.DiscardImportResponse], error) {
	s.f.record("DiscardImport", req.Header(), req.Msg)
	return connect.NewResponse(&v1.DiscardImportResponse{}), nil
}

func (s fakeImports) PasteImport(_ context.Context, req *connect.Request[v1.PasteImportRequest]) (*connect.Response[v1.PasteImportResponse], error) {
	s.f.record("PasteImport", req.Header(), req.Msg)
	return connect.NewResponse(&v1.PasteImportResponse{Source: &v1.Source{Table: req.Msg.Table}, Rows: 1}), nil
}

type fakeAnalyses struct {
	workbenchv1connect.UnimplementedAnalysisServiceHandler
	f *fakeServer
}

func (s fakeAnalyses) GetAnalysis(_ context.Context, req *connect.Request[v1.GetAnalysisRequest]) (*connect.Response[v1.GetAnalysisResponse], error) {
	s.f.record("GetAnalysis", req.Header(), req.Msg)
	if req.Msg.Name != "monthly" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no analysis "+req.Msg.Name))
	}
	return connect.NewResponse(&v1.GetAnalysisResponse{Analysis: &v1.Analysis{Id: 99, Name: "monthly"}}), nil
}

func (s fakeAnalyses) UpdateAnalysis(_ context.Context, req *connect.Request[v1.UpdateAnalysisRequest]) (*connect.Response[v1.UpdateAnalysisResponse], error) {
	s.f.record("UpdateAnalysis", req.Header(), req.Msg)
	return connect.NewResponse(&v1.UpdateAnalysisResponse{Analysis: &v1.Analysis{Id: 99, Name: "monthly", Warnings: []string{"weekly stopped working"}}}), nil
}

type fakeCatalog struct {
	workbenchv1connect.UnimplementedCatalogServiceHandler
	f *fakeServer
}

func (s fakeCatalog) DeleteTable(_ context.Context, req *connect.Request[v1.DeleteTableRequest]) (*connect.Response[v1.DeleteTableResponse], error) {
	s.f.record("DeleteTable", req.Header(), req.Msg)
	if !req.Msg.Cascade {
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("'orders' is used by monthly"))
	}
	return connect.NewResponse(&v1.DeleteTableResponse{Dropped: []string{"monthly", req.Msg.Name}}), nil
}

func (s fakeCatalog) SetTableNote(_ context.Context, req *connect.Request[v1.SetTableNoteRequest]) (*connect.Response[v1.SetTableNoteResponse], error) {
	s.f.record("SetTableNote", req.Header(), req.Msg)
	return connect.NewResponse(&v1.SetTableNoteResponse{Table: &v1.TableDetail{Name: req.Msg.Table}}), nil
}

func (s fakeCatalog) SearchWorkspace(_ context.Context, req *connect.Request[v1.SearchWorkspaceRequest]) (*connect.Response[v1.SearchWorkspaceResponse], error) {
	s.f.record("SearchWorkspace", req.Header(), req.Msg)
	return connect.NewResponse(&v1.SearchWorkspaceResponse{Hits: []*v1.SearchHit{
		{Kind: v1.SearchHitKind_SEARCH_HIT_KIND_COLUMN, Title: "ei_series.sheet", Table: "ei_series", Column: "sheet"},
		{
			Kind: v1.SearchHitKind_SEARCH_HIT_KIND_CELL, Id: 12, Snippet: "FROM read_xlsx('ei.xlsx', sheet = 'CO2 from Energy')",
			Line: 2, NotebookId: 3, NotebookTitle: "Emissions", CellPosition: 1, CellKind: v1.CellKind_CELL_KIND_SQL,
		},
	}}), nil
}

func (s fakeCatalog) GetTable(_ context.Context, req *connect.Request[v1.GetTableRequest]) (*connect.Response[v1.GetTableResponse], error) {
	s.f.record("GetTable", req.Header(), req.Msg)
	return connect.NewResponse(&v1.GetTableResponse{Table: &v1.TableDetail{
		Name: req.Msg.Name, Kind: v1.TableKind_TABLE_KIND_SOURCE, Engine: "Table", Description: "Never sum across\nentity_type.",
		Columns: []*v1.Column{{Name: "country", Type: "VARCHAR"}, {Name: "value", Type: "DOUBLE", Description: "In Mt\nCO2."}},
	}}), nil
}

func newFakeServer(t *testing.T) (*fakeServer, *httptest.Server) {
	t.Helper()
	f := &fakeServer{
		headers: map[string]http.Header{}, requests: map[string]any{},
		started: make(chan struct{}), canceled: make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.Handle(workbenchv1connect.NewWorkspaceServiceHandler(fakeWorkspaces{f: f}))
	mux.Handle(workbenchv1connect.NewQueryServiceHandler(fakeQuery{f: f}))
	mux.Handle(workbenchv1connect.NewNotebookServiceHandler(fakeNotebooks{f: f}))
	mux.Handle(workbenchv1connect.NewImportServiceHandler(fakeImports{f: f}))
	mux.Handle(workbenchv1connect.NewAnalysisServiceHandler(fakeAnalyses{f: f}))
	mux.Handle(workbenchv1connect.NewCatalogServiceHandler(fakeCatalog{f: f}))
	mux.Handle(workbenchv1connect.NewEntityServiceHandler(fakeEntities{f: f}))
	mux.HandleFunc("POST /api/workspaces/{id}/uploads", func(w http.ResponseWriter, r *http.Request) {
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		part, err := multipart.NewReader(r.Body, params["boundary"]).NextPart()
		if err != nil || part.FormName() != "file" {
			http.Error(w, `{"error":"no file"}`, http.StatusBadRequest)
			return
		}
		data, _ := io.ReadAll(part)
		f.record("upload", r.Header, r.PathValue("id")+":"+part.FileName()+":"+string(data))
		b, _ := protojson.Marshal(&v1.ImportPreview{
			DraftId: "d1", Kind: "file", Format: "csv", SuggestedTable: "orders",
			Columns: []*v1.PreviewColumn{{Name: "id", Type: "Int64"}},
		})
		_, _ = w.Write(b)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

// runCLI runs the client commands under a throwaway root, as the workbench binary would, with
// --server pointing at srv and the workbench environment variables cleared.
func runCLI(t *testing.T, srv *httptest.Server, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	return execCLI(context.Background(), t, nil, stdin, append([]string{"--server", srv.URL + "/"}, args...)...)
}

// execCLI runs the client commands with exactly these environment variables and arguments.
func execCLI(ctx context.Context, t *testing.T, env map[string]string, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	for _, k := range []string{envServer, envToken, envWorkspace} {
		t.Setenv(k, env[k])
	}
	root := &cobra.Command{Use: "workbench", SilenceErrors: true}
	Register(root)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err = root.ExecuteContext(ctx)
	return out.String(), errOut.String(), err
}

func TestHeadersOnEveryKindOfCall(t *testing.T) {
	f, srv := newFakeServer(t)
	f.rows = []string{`[1,"Berlin"]`}
	if _, _, err := runCLI(t, srv, "", "--token", "wbk_1_s", "-w", "sales", "query", "run", "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "orders.csv")
	if err := os.WriteFile(file, []byte("id\n1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, srv, "", "--token", "wbk_1_s", "-w", "sales", "imports", "file", file); err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{"ListWorkspaces", "RunQuery", "upload", "CommitImport"} {
		h := f.header(call)
		if h.Get("Authorization") != "Bearer wbk_1_s" || h.Get("X-Workbench-Via") != "cli" {
			t.Errorf("%s: headers %v", call, h)
		}
	}
	if got := f.request("upload"); got != "7:orders.csv:id\n1\n" {
		t.Errorf("upload got %q", got)
	}
	if got := f.request("CommitImport").(*v1.CommitImportRequest); got.Table != "orders" || got.DraftId != "d1" || got.WorkspaceId != 7 {
		t.Errorf("commit got %v", got)
	}
}

func TestQueryRun(t *testing.T) {
	f, srv := newFakeServer(t)
	f.rows = []string{`["18446744073709551615","Berlin"]`, `[2,null]`}

	out, errOut, err := runCLI(t, srv, "", "-w", "7", "query", "run", "--param", "country=DE", "SELECT", "*", "FROM", "t")
	if err != nil {
		t.Fatal(err)
	}
	want := "id                    city\n18446744073709551615  Berlin\n2                     NULL\n"
	if out != want {
		t.Errorf("table output:\n%s\nwant:\n%s", out, want)
	}
	if !strings.Contains(errOut, "truncated at --limit 100") {
		t.Errorf("stderr %q", errOut)
	}
	req := f.request("RunQuery").(*v1.RunQueryRequest)
	if req.Sql != "SELECT * FROM t" || req.GetLimit() != 100 || req.Params["country"] != "DE" || !strings.HasPrefix(req.GetQueryId(), "cli-") {
		t.Errorf("request %v", req)
	}

	out, _, err = runCLI(t, srv, "SELECT 2", "-w", "sales", "--json", "query", "run", "--limit", "1000", "-")
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"id":"18446744073709551615","city":"Berlin"}`+"\n"+`{"id":2,"city":null}`+"\n" {
		t.Errorf("ndjson output %q", out)
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "query", "run", "--limit", "501", "SELECT 1"); ExitCode(err) != ExitInvalid {
		t.Errorf("limit above 500 without --json: %v", err)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "query", "run", "SELECT broken"); err == nil || !strings.Contains(err.Error(), "Table with name nope does not exist! (Catalog error)") {
		t.Errorf("stream error: %v", err)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "query", "run", "SELECT cut"); err == nil || !strings.Contains(err.Error(), "ended early") {
		t.Errorf("stream without done: %v", err)
	}
	if _, _, err := runCLI(t, srv, "", "query", "run", "SELECT 1"); ExitCode(err) != ExitInvalid || !strings.Contains(err.Error(), "several workspaces") {
		t.Errorf("no workspace chosen: %v", err)
	}
}

func TestQueryCheck(t *testing.T) {
	f, srv := newFakeServer(t)
	out, _, err := runCLI(t, srv, "", "-w", "sales", "query", "check", "--cell", "42", "SELECT region FROM paid")
	if err != nil || out != "ok\n" {
		t.Fatalf("valid: %q %v", out, err)
	}
	if got := f.request("CheckQuery").(*v1.CheckQueryRequest); got.GetCellId() != 42 || got.Sql != "SELECT region FROM paid" {
		t.Errorf("request: %v", got)
	}
	_, _, err = runCLI(t, srv, "SELECT 1,\nSELECT regoin FROM t", "-w", "sales", "query", "check", "-")
	if ExitCode(err) != ExitFailure || err.Error() != `2:8: Binder: Referenced column "regoin" not found` {
		t.Errorf("problem: %v (exit %d)", err, ExitCode(err))
	}
	// A warning is said, on stderr, but the SQL runs: ok, exit 0.
	out, errOut, err := runCLI(t, srv, "", "-w", "sales", "query", "check", "--cell", "42", "SELECT * FROM orders")
	if err != nil || out != "ok\n" || !strings.Contains(errOut, "warning: 1:15: Warning: 'orders' is a table") {
		t.Errorf("warning: %q %q %v", out, errOut, err)
	}
	out, _, err = runCLI(t, srv, "", "-w", "sales", "--json", "query", "check", "SELECT regoin")
	// protojson varies its spacing from build to build.
	if ExitCode(err) != ExitFailure || !strings.Contains(strings.Join(strings.Fields(out), ""), `"line":2`) {
		t.Errorf("json: %q %v", out, err)
	}
}

func TestQueryExport(t *testing.T) {
	f, srv := newFakeServer(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "out.tsv")
	out, _, err := runCLI(t, srv, "", "-w", "sales", "query", "export", "SELECT 1", "-o", path)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "id,city\n1,Berlin\n" || !strings.Contains(out, "wrote "+path) {
		t.Errorf("file %q, output %q", b, out)
	}
	if got := f.request("ExportQuery").(*v1.ExportQueryRequest); got.Format != "tsv" {
		t.Errorf("format from extension: %q", got.Format)
	}

	f.exportFails = true
	failed := filepath.Join(dir, "failed.csv")
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "query", "export", "SELECT 1", "-o", failed); err == nil {
		t.Fatal("want an error")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "out.tsv" {
		t.Errorf("a failed export left files behind: %v", entries)
	}
}

func TestNotebookCommands(t *testing.T) {
	f, srv := newFakeServer(t)

	out, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Finance/  (folder 3)") || !strings.Contains(out, "12    Revenue") || !strings.Contains(out, "(top level)") {
		t.Errorf("list:\n%s", out)
	}

	out, _, err = runCLI(t, srv, "", "-w", "sales", "notebooks", "show", "Revenue", "--markdown")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "# Revenue\n") || !strings.Contains(out, "```sql\nSELECT {country:VARCHAR}\n```") {
		t.Errorf("markdown:\n%s", out)
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "rename", "12", "New title"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("UpdateNotebook").(*v1.UpdateNotebookRequest); got.GetTitle() != "New title" || got.Params != nil {
		t.Errorf("rename must not send params: %v", got)
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "move", "12", "--top"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("MoveNotebook").(*v1.MoveNotebookRequest); got.FolderId != nil {
		t.Errorf("move to top sent a folder: %v", got)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "move", "12", "--folder", "Finance"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("MoveNotebook").(*v1.MoveNotebookRequest); got.GetFolderId() != 3 {
		t.Errorf("move to folder: %v", got)
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "params", "clear", "12", "country"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("SetNotebookParam").(*v1.SetNotebookParamRequest); got.Value != nil || got.Name != "country" {
		t.Errorf("clear sent a value: %v", got)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "params", "set", "12", "country", ""); err != nil {
		t.Fatal(err)
	}
	if got := f.request("SetNotebookParam").(*v1.SetNotebookParamRequest); got.Value == nil || *got.Value != "" {
		t.Errorf("set empty value: %v", got)
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "cells", "update", "12", "41", "--name", "by_country"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("UpdateCell").(*v1.UpdateCellRequest); got.Content != nil || got.GetName() != "by_country" {
		t.Errorf("rename-only update touched content: %v", got)
	}

	f.rows = []string{`["DE"]`}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "cells", "run", "12", "41"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("RunQuery").(*v1.RunQueryRequest); got.GetCellId() != 41 || got.Params["country"] != "DE" || got.Sql != "SELECT {country:VARCHAR}" {
		t.Errorf("cell run request %v", got)
	}
	// The run is kept under the UI's row limit, so the open notebook shows it; only --limit rows print.
	if got := f.request("RunQuery").(*v1.RunQueryRequest); got.GetLimit() != uiCellRows {
		t.Errorf("cell run limit %d, want %d", got.GetLimit(), uiCellRows)
	}
	out, _, err = runCLI(t, srv, "", "-w", "sales", "cells", "reads", "12")
	if err != nil || f.request("GetCellDependencies").(*v1.GetCellDependenciesRequest).NotebookId != 12 ||
		!strings.Contains(out, "41    -") || !strings.Contains(out, "42    by_country (cell 41), error: Cell 42 reads 'later'") ||
		!strings.Contains(out, ", warning: 'orders' is a table: cell 41 (orders) above") {
		t.Errorf("cells reads: %v\n%s", err, out)
	}

	// Every notebook of the workspace; notebook 13 has none.
	out, _, err = runCLI(t, srv, "", "-w", "sales", "cells", "conflicts")
	if err != nil || !strings.Contains(out, "NOTEBOOK") || strings.Count(out, "\n") != 2 ||
		!strings.Contains(strings.Join(strings.Fields(out), " "), "12 Revenue 41 1 orders table cells 42") {
		t.Errorf("cells conflicts: %v\n%s", err, out)
	}
	out, _, err = runCLI(t, srv, "", "-w", "sales", "--json", "cells", "conflicts", "Scratch")
	if err != nil || strings.TrimSpace(out) != "[]" || f.request("GetCellDependencies").(*v1.GetCellDependenciesRequest).NotebookId != 13 {
		t.Errorf("cells conflicts Scratch: %v\n%s", err, out)
	}
	out, _, err = runCLI(t, srv, "", "-w", "sales", "--json", "cells", "conflicts", "12")
	if err != nil || !strings.Contains(strings.Join(strings.Fields(out), ""), `"cellId":41,"position":1,"name":"orders","kind":"table","readBy":[42]`) {
		t.Errorf("cells conflicts --json: %v\n%s", err, out)
	}

	f.rows = []string{`["DE"]`, `["FR"]`, `["IT"]`}
	out, errOut, err := runCLI(t, srv, "", "-w", "sales", "cells", "run", "12", "41", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "\n") != 3 || strings.Contains(out, "IT") || !strings.Contains(errOut, "(2 rows; truncated at --limit 2") {
		t.Errorf("cell run --limit 2:\n%s%s", out, errOut)
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "show", "99"); ExitCode(err) != ExitNotFound {
		t.Errorf("missing notebook: %v", err)
	}
}

func TestAnalysisUpdateByName(t *testing.T) {
	f, srv := newFakeServer(t)
	out, _, err := runCLI(t, srv, "", "-w", "sales", "analyses", "update", "monthly", "--materialization", "table")
	if err != nil {
		t.Fatal(err)
	}
	got := f.request("UpdateAnalysis").(*v1.UpdateAnalysisRequest)
	if got.AnalysisId != 99 || got.Sql != nil || got.Materialization != v1.Materialization_MATERIALIZATION_TABLE {
		t.Errorf("request %v", got)
	}
	if !strings.Contains(out, "warning: weekly stopped working") {
		t.Errorf("output %q", out)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "analyses", "update", "monthly"); ExitCode(err) != ExitInvalid {
		t.Errorf("nothing to change: %v", err)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "analyses", "refresh", "nope"); ExitCode(err) != ExitNotFound {
		t.Errorf("unknown analysis: %v", err)
	}
}

func TestTablesDrop(t *testing.T) {
	f, srv := newFakeServer(t)
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "drop", "orders"); ExitCode(err) != ExitInvalid || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("without --yes: %v", err)
	}
	if f.request("DeleteTable") != nil {
		t.Fatal("dropped without --yes")
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "drop", "orders", "--yes"); ExitCode(err) != ExitInvalid || !strings.Contains(err.Error(), "used by monthly") {
		t.Errorf("with dependents: %v", err)
	}
	out, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "drop", "orders", "--yes", "--cascade")
	if err != nil {
		t.Fatal(err)
	}
	got := f.request("DeleteTable").(*v1.DeleteTableRequest)
	if got.Name != "orders" || !got.Cascade || got.WorkspaceId == 0 {
		t.Errorf("request %v", got)
	}
	if out != "dropped monthly\ndropped orders\n" {
		t.Errorf("output %q", out)
	}
}

func TestImportsReplace(t *testing.T) {
	f, srv := newFakeServer(t)
	file := filepath.Join(t.TempDir(), "orders.csv")
	if err := os.WriteFile(file, []byte("id\n1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := runCLI(t, srv, "", "-w", "sales", "imports", "file", file, "--table", "orders", "--replace")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.request("CommitImport").(*v1.CommitImportRequest); !got.Replace || got.Table != "orders" {
		t.Errorf("request %v", got)
	}
	if !strings.Contains(out, "replaced the rows of orders: now 2 rows") {
		t.Errorf("output %q", out)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "imports", "paste", "--table", "cities", "--replace", "-f", file); err != nil {
		t.Fatal(err)
	}
	if got := f.request("PasteImport").(*v1.PasteImportRequest); !got.Replace {
		t.Errorf("paste request %v", got)
	}
}

func TestTablesNote(t *testing.T) {
	f, srv := newFakeServer(t)
	out, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "note", "ei_series", "--column", "value", "In", "Mt", "CO2.")
	if err != nil {
		t.Fatal(err)
	}
	got := f.request("SetTableNote").(*v1.SetTableNoteRequest)
	if got.Table != "ei_series" || got.GetColumn() != "value" || got.Description != "In Mt CO2." {
		t.Errorf("request %v", got)
	}
	if out != "noted ei_series.value\n" {
		t.Errorf("output %q", out)
	}
	if _, _, err := runCLI(t, srv, "Never sum.", "-w", "sales", "tables", "note", "ei_series", "-"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("SetTableNote").(*v1.SetTableNoteRequest); got.Column != nil || got.Description != "Never sum." {
		t.Errorf("stdin request %v", got)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "tables", "note", "ei_series", "--clear"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("SetTableNote").(*v1.SetTableNoteRequest); got.Description != "" {
		t.Errorf("clear request %v", got)
	}
	for _, args := range [][]string{{"ei_series"}, {"ei_series", "--clear", "text"}} {
		if _, _, err := runCLI(t, srv, "", append([]string{"-w", "sales", "tables", "note"}, args...)...); ExitCode(err) != ExitInvalid {
			t.Errorf("%v: %v", args, err)
		}
	}

	out, _, err = runCLI(t, srv, "", "-w", "sales", "tables", "describe", "ei_series")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"note: Never sum across\n  entity_type.", "NOTE", "In Mt CO2."} {
		if !strings.Contains(out, want) {
			t.Errorf("describe lacks %q:\n%s", want, out)
		}
	}
}

func TestServerUnreachable(t *testing.T) {
	_, srv := newFakeServer(t)
	srv.Close()
	_, _, err := runCLI(t, srv, "", "workspaces", "list")
	if ExitCode(err) != ExitUnavailable || !strings.Contains(err.Error(), "cannot reach") {
		t.Errorf("got %v", err)
	}
}

func TestSettingsFromEnvironment(t *testing.T) {
	f, srv := newFakeServer(t)
	f.rows = []string{`[1,"Berlin"]`}
	env := map[string]string{envServer: srv.URL, envToken: "env-token", envWorkspace: "ops"}
	if _, _, err := execCLI(context.Background(), t, env, "", "query", "run", "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if h := f.header("RunQuery"); h.Get("Authorization") != "Bearer env-token" {
		t.Errorf("token from env: %v", h)
	}
	if got := f.request("RunQuery").(*v1.RunQueryRequest); got.WorkspaceId != 8 {
		t.Errorf("workspace from env: %d", got.WorkspaceId)
	}

	// Flags win over the environment, and may follow the subcommand.
	env[envServer] = "http://127.0.0.1:1"
	out, _, err := execCLI(context.Background(), t, env, "", "query", "run", "SELECT 1", "--json", "-w", "sales", "--token", "flag-token", "--server", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if h := f.header("RunQuery"); h.Get("Authorization") != "Bearer flag-token" {
		t.Errorf("token flag: %v", h)
	}
	if got := f.request("RunQuery").(*v1.RunQueryRequest); got.WorkspaceId != 7 {
		t.Errorf("workspace flag: %d", got.WorkspaceId)
	}
	if out != `{"id":1,"city":"Berlin"}`+"\n" {
		t.Errorf("--json after the subcommand: %q", out)
	}
}

func TestInterruptStopsQuery(t *testing.T) {
	f, srv := newFakeServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-f.started
		cancel()
	}()
	_, _, err := execCLI(ctx, t, nil, "", "--server", srv.URL, "-w", "sales", "query", "run", "SELECT slow")
	if ExitCode(err) != ExitCanceled {
		t.Fatalf("got %v (code %d)", err, ExitCode(err))
	}
	select {
	case <-f.canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("the server never saw the query canceled")
	}
}

func TestFolderCommands(t *testing.T) {
	f, srv := newFakeServer(t)

	out, _, err := runCLI(t, srv, "", "-w", "sales", "folders", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"3   Finance  Finance       1", "5     2026   Finance/2026  0", "7     2026   Sales/2026    0"} {
		if !strings.Contains(out, want) {
			t.Errorf("folders list lacks %q:\n%s", want, out)
		}
	}

	out, _, err = runCLI(t, srv, "", "-w", "sales", "folders", "create", "Q1", "--parent", "Sales/2026")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.request("CreateFolder").(*v1.CreateFolderRequest); got.GetParentId() != 7 || got.Name != "Q1" || !strings.Contains(out, "in Sales/2026") {
		t.Errorf("create: %v, %q", got, out)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "folders", "create", "Top"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("CreateFolder").(*v1.CreateFolderRequest); got.ParentId != nil {
		t.Errorf("top-level create sent a parent: %v", got)
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "folders", "move", "finance/2026", "--parent", "Sales"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("MoveFolder").(*v1.MoveFolderRequest); got.FolderId != 5 || got.GetParentId() != 6 {
		t.Errorf("move: %v", got)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "folders", "move", "5", "--top"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("MoveFolder").(*v1.MoveFolderRequest); got.ParentId != nil {
		t.Errorf("move to top sent a parent: %v", got)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "folders", "move", "Sales", "--parent", "Sales"); ExitCode(err) != ExitInvalid {
		t.Errorf("server refusal: %v", err)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "folders", "move", "Sales"); ExitCode(err) != ExitInvalid {
		t.Errorf("no destination: %v", err)
	}

	_, _, err = runCLI(t, srv, "", "-w", "sales", "notebooks", "move", "12", "--folder", "2026")
	if ExitCode(err) != ExitInvalid || !strings.Contains(err.Error(), "Finance/2026") || !strings.Contains(err.Error(), "Sales/2026") {
		t.Errorf("ambiguous name: %v", err)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "move", "12", "--folder", "Sales/2026"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("MoveNotebook").(*v1.MoveNotebookRequest); got.GetFolderId() != 7 {
		t.Errorf("notebook move by path: %v", got)
	}
}

// imports paste reads a positional PATH, --file PATH or stdin (-); the format follows the file's
// extension unless --format is given.
func TestImportsPaste(t *testing.T) {
	dir := t.TempDir()
	jsonl := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(jsonl, []byte(`{"a":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "events.txt")
	if err := os.WriteFile(txt, []byte("a\n1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		stdin      string
		args       []string
		wantFormat string
		wantData   string
		wantCode   int
	}{
		{name: "positional path", args: []string{jsonl}, wantFormat: "jsonl", wantData: `{"a":1}` + "\n"},
		{name: "--file path", args: []string{"-f", jsonl}, wantFormat: "jsonl", wantData: `{"a":1}` + "\n"},
		{name: "--format wins", args: []string{"--format", "csv", jsonl}, wantFormat: "csv", wantData: `{"a":1}` + "\n"},
		{name: "unknown extension", args: []string{txt}, wantFormat: "csv", wantData: "a\n1\n"},
		{name: "stdin", stdin: "a\tb\n", args: []string{"--format", "tsv", "-"}, wantFormat: "tsv", wantData: "a\tb\n"},
		{name: "both", args: []string{"-f", jsonl, jsonl}, wantCode: ExitInvalid},
		{name: "neither", args: nil, wantCode: ExitInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, srv := newFakeServer(t)
			args := append([]string{"-w", "sales", "imports", "paste", "--table", "events"}, c.args...)
			_, _, err := runCLI(t, srv, c.stdin, args...)
			if code := ExitCode(err); code != c.wantCode {
				t.Fatalf("exit code %d (%v), want %d", code, err, c.wantCode)
			}
			if c.wantCode != 0 {
				return
			}
			got := f.request("PasteImport").(*v1.PasteImportRequest)
			if got.Format != c.wantFormat || got.Data != c.wantData || got.Table != "events" {
				t.Errorf("pasted %q as %s into %s", got.Data, got.Format, got.Table)
			}
		})
	}
}

// The type flags re-preview the draft with the schema and detection, and commit with them and the
// excluded columns (matched to the preview's, ignoring case); paste sends them along.
func TestImportsTypeFlags(t *testing.T) {
	dir := t.TempDir()
	csv := filepath.Join(dir, "orders.csv")
	schema := filepath.Join(dir, "schema.sql")
	if err := os.WriteFile(csv, []byte("id,Notes\n1,x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(schema, []byte("CREATE TABLE t (id TEXT)"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, srv := newFakeServer(t)
	_, stderr, err := runCLI(t, srv, "", "-w", "sales", "imports", "file", csv, "--types-file", schema, "--type-detection", "full", "--exclude", "notes")
	if err != nil {
		t.Fatal(err)
	}
	pv := f.request("PreviewImport").(*v1.PreviewImportRequest)
	if pv.DraftId != "d1" || pv.Options.GetSchema() != "CREATE TABLE t (id TEXT)" || pv.Options.GetTypeDetection() != "full" {
		t.Errorf("preview %v", pv)
	}
	cm := f.request("CommitImport").(*v1.CommitImportRequest)
	if cm.Options.GetSchema() == "" || len(cm.Columns) != 1 || cm.Columns[0].Key != "Notes" || cm.Columns[0].GetInclude() {
		t.Errorf("commit %v", cm)
	}
	if !strings.Contains(stderr, "VARCHAR (detected BIGINT)") {
		t.Errorf("preview output %q", stderr)
	}

	for _, bad := range [][]string{
		{"--exclude", "nope"}, {"--type-detection", "guess"}, {"--types", "a int", "--types-file", schema},
	} {
		_, _, err := runCLI(t, srv, "", append([]string{"-w", "sales", "imports", "file", csv}, bad...)...)
		if ExitCode(err) != ExitInvalid {
			t.Errorf("%v: got %v", bad, err)
		}
	}

	_, _, err = runCLI(t, srv, "a,b\n1,2\n", "-w", "sales", "imports", "paste", "--table", "t", "--types", "a int", "--exclude", "b", "-")
	if err != nil {
		t.Fatal(err)
	}
	pr := f.request("PasteImport").(*v1.PasteImportRequest)
	if pr.Options.GetSchema() != "a int" || len(pr.Columns) != 1 || pr.Columns[0].Key != "b" || pr.Columns[0].GetInclude() {
		t.Errorf("paste %v", pr)
	}
}

// A file that can't be read fails the upload with that reason, not as an unreachable server, and the
// upload has finished with the file before the command returns.
func TestImportsFileUnreadable(t *testing.T) {
	_, srv := newFakeServer(t)
	_, _, err := runCLI(t, srv, "", "-w", "sales", "imports", "file", t.TempDir())
	if err == nil || ExitCode(err) == ExitUnavailable || !strings.Contains(err.Error(), "read the file") {
		t.Fatalf("got %v (exit code %d)", err, ExitCode(err))
	}
}

func TestSearch(t *testing.T) {
	f, srv := newFakeServer(t)
	out, _, err := runCLI(t, srv, "", "-w", "sales", "search", "CO2 from Energy", "sheet", "-n", "5")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.request("SearchWorkspace").(*v1.SearchWorkspaceRequest); got.Query != `"CO2 from Energy" sheet` || got.Limit != 5 {
		t.Errorf("request %v", got)
	}
	want := "column    ei_series.sheet\n" +
		"cell      cell 12, #2 in notebook 3 \"Emissions\"\n" +
		"          2: FROM read_xlsx('ei.xlsx', sheet = 'CO2 from Energy')\n"
	if out != want {
		t.Errorf("output %q, want %q", out, want)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "search"); err == nil {
		t.Errorf("no query: %v", err)
	}
}
