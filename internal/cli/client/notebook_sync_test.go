package client

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
)

// liveNotebook is a notebook service that keeps one notebook's cells, for push and pull, and counts the
// writes it is sent.
type liveNotebook struct {
	workbenchv1connect.UnimplementedNotebookServiceHandler
	mu     sync.Mutex
	exists bool
	title  string
	params map[string]string
	cells  []*v1.Cell
	nextID int64
	writes map[string]int
}

func (s *liveNotebook) wrote(name string) {
	s.writes[name]++
}

func (s *liveNotebook) find(id int64) (*v1.Cell, error) {
	for _, c := range s.cells {
		if c.Id == id {
			return c, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("Cell not found"))
}

func (s *liveNotebook) add(c *v1.Cell) *v1.Cell {
	s.nextID++
	c.Id = s.nextID
	if c.Key != nil {
		for _, x := range s.cells {
			if x.Key != nil && *x.Key == *c.Key {
				panic("duplicate key " + *c.Key)
			}
		}
	}
	s.cells = append(s.cells, c)
	return c
}

func (s *liveNotebook) ListNotebooks(context.Context, *connect.Request[v1.ListNotebooksRequest]) (*connect.Response[v1.ListNotebooksResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := &v1.ListNotebooksResponse{}
	if s.exists {
		res.Notebooks = []*v1.Notebook{{Id: 12, Title: s.title}}
	}
	return connect.NewResponse(res), nil
}

func (s *liveNotebook) CreateNotebook(_ context.Context, req *connect.Request[v1.CreateNotebookRequest]) (*connect.Response[v1.CreateNotebookResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("CreateNotebook")
	s.exists, s.title = true, req.Msg.GetTitle()
	return connect.NewResponse(&v1.CreateNotebookResponse{Notebook: &v1.Notebook{Id: 12, Title: s.title}}), nil
}

func (s *liveNotebook) GetNotebook(context.Context, *connect.Request[v1.GetNotebookRequest]) (*connect.Response[v1.GetNotebookResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cells := make([]*v1.Cell, len(s.cells))
	for i, c := range s.cells {
		cells[i] = cloneCell(c)
		cells[i].Position = int32(i)
	}
	return connect.NewResponse(&v1.GetNotebookResponse{Notebook: &v1.Notebook{Id: 12, Title: s.title, Params: maps.Clone(s.params)}, Cells: cells}), nil
}

func (s *liveNotebook) UpdateNotebook(_ context.Context, req *connect.Request[v1.UpdateNotebookRequest]) (*connect.Response[v1.UpdateNotebookResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("UpdateNotebook")
	s.params = req.Msg.Params.GetValues()
	return connect.NewResponse(&v1.UpdateNotebookResponse{}), nil
}

func (s *liveNotebook) AddCell(_ context.Context, req *connect.Request[v1.AddCellRequest]) (*connect.Response[v1.AddCellResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("AddCell")
	m := req.Msg
	c := s.add(&v1.Cell{Kind: m.Kind, Content: m.GetContent(), Name: m.Name, Key: m.Key})
	return connect.NewResponse(&v1.AddCellResponse{Cell: cloneCell(c)}), nil
}

func (s *liveNotebook) UpdateCell(_ context.Context, req *connect.Request[v1.UpdateCellRequest]) (*connect.Response[v1.UpdateCellResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("UpdateCell")
	c, err := s.find(req.Msg.CellId)
	if err != nil {
		return nil, err
	}
	if req.Msg.Content != nil {
		c.Content = *req.Msg.Content
	}
	if req.Msg.Name != nil {
		c.Name = req.Msg.Name
	}
	if req.Msg.Key != nil {
		c.Key = req.Msg.Key
	}
	return connect.NewResponse(&v1.UpdateCellResponse{Cell: cloneCell(c)}), nil
}

func (s *liveNotebook) DeleteCell(_ context.Context, req *connect.Request[v1.DeleteCellRequest]) (*connect.Response[v1.DeleteCellResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("DeleteCell")
	s.cells = slices.DeleteFunc(s.cells, func(c *v1.Cell) bool { return c.Id == req.Msg.CellId })
	return connect.NewResponse(&v1.DeleteCellResponse{}), nil
}

func (s *liveNotebook) ReorderCells(_ context.Context, req *connect.Request[v1.ReorderCellsRequest]) (*connect.Response[v1.ReorderCellsResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("ReorderCells")
	if len(req.Msg.OrderedIds) != len(s.cells) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("orderedIds must list every cell"))
	}
	var out []*v1.Cell
	for _, id := range req.Msg.OrderedIds {
		c, err := s.find(id)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	s.cells = out
	return connect.NewResponse(&v1.ReorderCellsResponse{}), nil
}

func liveChartConfig(source int64, typ, x string, y []string, labels map[string]string) *structpb.Struct {
	ys := make([]any, len(y))
	for i, v := range y {
		ys[i] = v
	}
	cfg := map[string]any{"sourceCellId": float64(source), "type": typ, "x": x, "y": ys}
	if len(labels) > 0 {
		l := map[string]any{}
		for k, v := range labels {
			l[k] = v
		}
		cfg["labels"] = l
	}
	st, err := structpb.NewStruct(cfg)
	if err != nil {
		panic(err)
	}
	return st
}

func (s *liveNotebook) CreateChart(_ context.Context, req *connect.Request[v1.CreateChartRequest]) (*connect.Response[v1.CreateChartResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("CreateChart")
	m := req.Msg
	c := s.add(&v1.Cell{
		Kind: v1.CellKind_CELL_KIND_CHART, Name: m.Name, Key: m.Key,
		Config: liveChartConfig(m.SourceCellId, orDefault(m.GetType(), "bar"), m.GetX(), m.Y, m.Labels),
	})
	return connect.NewResponse(&v1.CreateChartResponse{Cell: cloneCell(c)}), nil
}

func (s *liveNotebook) UpdateChart(_ context.Context, req *connect.Request[v1.UpdateChartRequest]) (*connect.Response[v1.UpdateChartResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote("UpdateChart")
	m := req.Msg
	c, err := s.find(m.CellId)
	if err != nil {
		return nil, err
	}
	labels := chartFromConfig(c.Config).labels
	if labels == nil {
		labels = map[string]string{}
	}
	for k, v := range m.Labels {
		if v == "" {
			delete(labels, k)
		} else {
			labels[k] = v
		}
	}
	c.Config = liveChartConfig(m.GetSourceCellId(), orDefault(m.GetType(), "bar"), m.GetX(), m.Y, labels)
	return connect.NewResponse(&v1.UpdateChartResponse{Cell: cloneCell(c)}), nil
}

func cloneCell(c *v1.Cell) *v1.Cell { return proto.Clone(c).(*v1.Cell) }

func newNotebookServer(t *testing.T) (*liveNotebook, *httptest.Server) {
	t.Helper()
	f := &fakeServer{headers: map[string]http.Header{}, requests: map[string]any{}}
	nb := &liveNotebook{writes: map[string]int{}}
	mux := http.NewServeMux()
	mux.Handle(workbenchv1connect.NewWorkspaceServiceHandler(fakeWorkspaces{f: f}))
	mux.Handle(workbenchv1connect.NewNotebookServiceHandler(nb))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return nb, srv
}

func (s *liveNotebook) take() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.writes
	s.writes = map[string]int{}
	return w
}

func TestNotebookPushAndPull(t *testing.T) {
	nb, srv := newNotebookServer(t)
	dir := writeFiles(t, map[string]string{
		"notebook.yaml":           "title: Transition\nparams:\n  year: \"2025\"\n",
		"01_intro.md":             "<!-- name: Intro -->\n# Hello\n",
		"02_co2.sql":              "-- name: CO2\nSELECT year, co2 FROM t\n",
		"03_co2_chart.chart.yaml": "title: CO2 chart\nsource: co2\ntype: line\nx: year\ny: [co2]\n",
		"README.md":               "Not a cell.\n",
	})
	push := func(args ...string) string {
		t.Helper()
		out, _, err := runCLI(t, srv, "", append([]string{"-w", "sales", "notebooks", "push", dir}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "push", dir); ExitCode(err) != ExitNotFound || !strings.Contains(err.Error(), "--create") {
		t.Fatalf("missing notebook without --create: %v", err)
	}
	if out := push("--create", "--dry-run"); !strings.Contains(out, "would have: notebook 0: 3 added") || len(nb.take()) != 0 {
		t.Errorf("dry run: %q", out)
	}
	if out := push("--create"); !strings.Contains(out, "3 added, 0 updated, 0 unchanged, 0 deleted, parameters set") {
		t.Errorf("first push: %q", out)
	}
	if w := nb.take(); w["CreateNotebook"] != 1 || w["AddCell"] != 2 || w["CreateChart"] != 1 || w["UpdateNotebook"] != 1 || w["UpdateCell"] != 0 {
		t.Errorf("first push writes: %v", w)
	}
	chart := chartFromConfig(nb.cells[2].Config)
	if nb.cells[2].GetKey() != "co2_chart" || nb.cells[2].GetName() != "CO2 chart" || chart.source != nb.cells[1].Id || chart.typ != "line" {
		t.Errorf("chart cell %v", nb.cells[2])
	}

	// The same folder again changes nothing.
	if out := push(); !strings.Contains(out, "0 added, 0 updated, 3 unchanged, 0 deleted") {
		t.Errorf("second push: %q", out)
	}
	if w := nb.take(); len(w) != 0 {
		t.Errorf("second push wrote: %v", w)
	}

	// One edited file updates one cell; a cell added in the UI keeps its place.
	nb.mu.Lock()
	nb.add(&v1.Cell{Kind: v1.CellKind_CELL_KIND_MARKDOWN, Content: "from the UI"})
	nb.mu.Unlock()
	if err := os.WriteFile(filepath.Join(dir, "02_co2.sql"), []byte("-- name: CO2\nSELECT year, co2 FROM t WHERE year > 2000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := push(); !strings.Contains(out, "0 added, 1 updated, 2 unchanged, 0 deleted") || strings.Contains(out, "reordered") {
		t.Errorf("edit push: %q", out)
	}
	if w := nb.take(); w["UpdateCell"] != 1 || len(w) != 1 {
		t.Errorf("edit push writes: %v", w)
	}

	// Renumbering reorders; --prune deletes keyed cells without a file and keeps the UI's cell.
	if err := os.Rename(filepath.Join(dir, "01_intro.md"), filepath.Join(dir, "09_intro.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "03_co2_chart.chart.yaml")); err != nil {
		t.Fatal(err)
	}
	if out := push("--prune"); !strings.Contains(out, "1 deleted, reordered") {
		t.Errorf("prune push: %q", out)
	}
	var got []string
	for _, c := range nb.cells {
		got = append(got, orDefault(c.GetKey(), "(ui)"))
	}
	if strings.Join(got, ",") != "co2,intro,(ui)" {
		t.Errorf("cells after prune: %v", got)
	}
	nb.take()

	// Pull writes a folder that pushes back unchanged, and gives the UI's cell a key.
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "README.md"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "07_stray.sql"), []byte("SELECT 0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "pull", "Transition", out); ExitCode(err) != ExitInvalid || !strings.Contains(err.Error(), "07_stray.sql") {
		t.Fatalf("pull over a foreign file: %v", err)
	}
	if w := nb.take(); len(w) != 0 {
		t.Errorf("a refused pull wrote: %v", w)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "pull", "Transition", out, "--force"); err != nil {
		t.Fatal(err)
	}
	if w := nb.take(); w["UpdateCell"] != 1 {
		t.Errorf("pull writes: %v", w)
	}
	files, _ := os.ReadDir(out)
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
	}
	if strings.Join(names, ",") != "01_co2.sql,02_intro.md,03_markdown_4.md,README.md,notebook.yaml" {
		t.Errorf("pulled files: %v", names)
	}
	if _, _, err := runCLI(t, srv, "", "-w", "sales", "notebooks", "push", out); err != nil {
		t.Fatal(err)
	}
	if w := nb.take(); len(w) != 0 {
		t.Errorf("pushing a pull wrote: %v", w)
	}
}
