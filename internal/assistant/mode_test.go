package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

func TestModeFor(t *testing.T) {
	tests := []struct {
		role entities.Role
		ask  entities.AIMode
		want entities.AIMode
	}{
		{entities.RoleViewer, "", entities.AIModeCubes},
		{entities.RoleViewer, entities.AIModeNotebook, entities.AIModeCubes},
		{entities.RoleViewer, entities.AIModeCubes, entities.AIModeCubes},
		{entities.RoleEditor, "", entities.AIModeNotebook},
		{entities.RoleEditor, entities.AIModeNotebook, entities.AIModeNotebook},
		{entities.RoleEditor, entities.AIModeCubes, entities.AIModeCubes},
		{entities.RoleOwner, "", entities.AIModeNotebook},
	}
	for _, tt := range tests {
		if got := ModeFor(entities.WorkspaceAccess{Role: tt.role}, tt.ask); got != tt.want {
			t.Errorf("%s asking %q: %q, want %q", tt.role, tt.ask, got, tt.want)
		}
	}
}

// TestCubeModeRunsOnlyCubeTools: a viewer's reply offers only the cube tools (and the registry), and a
// call to any other tool the model makes anyway, search and lineage included, is refused without running.
func TestCubeModeRunsOnlyCubeTools(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.tools.cubes = true
	const ran = `{"measures":["orders.revenue"],"dimensions":["orders.region"],"limit":50}`
	e.tools.answer = func(c ToolCall, sink Sink) ToolOutput {
		if c.Name == "query_cube" {
			sink.CubeQuery(ran)
			return ToolOutput{Call: c, Content: "orders.region\torders.revenue\nNorth\t10"}
		}
		return ToolOutput{Call: c, Content: "cube orders"}
	}
	viewer := e.ws
	viewer.Role = entities.RoleViewer

	e.stub.queue("/v1/chat/completions",
		sse(
			toolDelta(0, "c1", "run_query", `{"sql": "SELECT * FROM orders"}`),
			toolDelta(1, "c2", "propose_cell", `{"kind": "sql", "content": "SELECT 1"}`),
			toolDelta(2, "c3", "list_cubes", `{}`),
			toolDelta(3, "c4", "query_cube", `{"measures": ["orders.revenue"], "dimensions": ["orders.region"]}`),
			toolDelta(4, "c5", "search_workspace", `{"query": "orders"}`),
			toolDelta(5, "c6", "lineage", `{"name": "orders"}`),
			toolDelta(6, "c7", "describe_cube", `{"cube": "orders"}`),
			toolDelta(7, "c8", "entities", `{"query": "IDN"}`),
			finishTools, "[DONE]"),
		sse(textDelta("North sold 10.", "stop"), "[DONE]"),
	)
	key := e.addKey(t, e.ann, NewKey{Provider: "openai_compatible", Model: "m", BaseURL: e.stub.URL + "/v1", APIKey: "k"})
	// Asking for the notebook mode doesn't help a viewer.
	p, err := e.svc.Prepare(ctx, viewer, null.Int{}, entities.AIModeNotebook, key, "Revenue by region?")
	if err != nil {
		t.Fatal(err)
	}
	ev := &events{}
	if err := e.svc.Run(ctx, p, ev); err != nil {
		t.Fatal(err)
	}

	calls := e.stub.calls("/v1/chat/completions")
	var first struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(calls[0].body, &first); err != nil {
		t.Fatal(err)
	}
	var offered []string
	for _, tl := range first.Tools {
		offered = append(offered, tl.Function.Name)
	}
	if got := strings.Join(offered, ","); got != "entities,list_cubes,describe_cube,query_cube" {
		t.Errorf("offered: %s", got)
	}
	msgs := messagesOf(t, calls[0].body)
	if sys, _ := msgs[0]["content"].(string); !strings.Contains(sys, "only use the\nworkspace's cubes") {
		t.Errorf("system prompt: %q", sys)
	}
	var ranNames []string
	for _, c := range e.tools.calls {
		ranNames = append(ranNames, c.Name)
	}
	if got := strings.Join(ranNames, ","); got != "list_cubes,query_cube,describe_cube,entities" {
		t.Errorf("ran: %s", got)
	}
	if got := fmt.Sprint(ev.ok); got != "[false false true true false false true true]" {
		t.Errorf("ok = %s", got)
	}
	if len(ev.prop) != 0 || len(ev.cube) != 1 || ev.cube[0] != ran {
		t.Errorf("proposals %v, cube queries %v", ev.prop, ev.cube)
	}
	// The model was told why.
	for _, m := range messagesOf(t, calls[1].body) {
		if (m["tool_call_id"] == "c1" || m["tool_call_id"] == "c5" || m["tool_call_id"] == "c6") && !strings.Contains(m["content"].(string), "Not available: only list_cubes, describe_cube, entities, query_cube can be used here.") {
			t.Errorf("refusal: %v", m)
		}
	}

	th, err := e.svc.Thread(ctx, viewer, null.Int{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if th.Mode != entities.AIModeCubes || len(th.Messages) != 2 {
		t.Fatalf("thread: %+v", th)
	}
	tools := th.Messages[1].Tools
	if len(tools) != 8 || tools[3].CubeQuery.String != ran || tools[2].CubeQuery.Valid || tools[0].OK.Bool {
		t.Errorf("recorded tools: %+v", tools)
	}
}

// TestModesKeepSeparateThreads: an editor's cube questions don't share history with their notebook
// thread, and a viewer's thread is theirs alone.
func TestModesKeepSeparateThreads(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.tools.cubes = true
	nb, err := e.svc.notebooks.Create(ctx, e.ws, "Report", null.Int{})
	if err != nil {
		t.Fatal(err)
	}
	at := null.IntFrom(nb.ID)
	e.stub.queue("/v1/chat/completions", sse(textDelta("Hi.", "stop"), "[DONE]"))
	key := e.addKey(t, e.ann, NewKey{Provider: "openai_compatible", Model: "m", BaseURL: e.stub.URL + "/v1", APIKey: "k"})

	p, err := e.svc.Prepare(ctx, e.ws, at, entities.AIModeCubes, key, "cube question")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Run(ctx, p, &events{}); err != nil {
		t.Fatal(err)
	}
	cubes, _ := e.svc.Thread(ctx, e.ws, at, entities.AIModeCubes)
	book, _ := e.svc.Thread(ctx, e.ws, at, "")
	if cubes.ID == book.ID || len(cubes.Messages) != 2 || len(book.Messages) != 0 || book.Mode != entities.AIModeNotebook {
		t.Fatalf("cubes %+v, notebook %+v", cubes, book)
	}
	// The notebook thread runs with every tool and none of the cube thread's history.
	p, err = e.svc.Prepare(ctx, e.ws, at, "", key, "notebook question")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Run(ctx, p, &events{}); err != nil {
		t.Fatal(err)
	}
	calls := e.stub.calls("/v1/chat/completions")
	if body := string(calls[1].body); strings.Contains(body, "cube question") || !strings.Contains(body, `"run_query"`) {
		t.Errorf("notebook request: %s", body)
	}

	// Bob, a viewer, gets his own cube thread, whatever mode he asks for.
	bob := e.ws
	bob.UserID, bob.Role = e.bob, entities.RoleViewer
	mine, err := e.svc.Thread(ctx, bob, at, entities.AIModeNotebook)
	if err != nil {
		t.Fatal(err)
	}
	if mine.ID == cubes.ID || mine.Mode != entities.AIModeCubes || len(mine.Messages) != 0 {
		t.Errorf("viewer thread: %+v", mine)
	}
	if err := e.svc.Reset(ctx, bob, at, ""); err != nil {
		t.Fatal(err)
	}
	if again, _ := e.svc.Thread(ctx, e.ws, at, entities.AIModeCubes); again.ID != cubes.ID || len(again.Messages) != 2 {
		t.Errorf("a viewer's reset touched the editor's thread: %+v", again)
	}
}

func TestCubeModeNeedsCubes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	key := e.addKey(t, e.ann, NewKey{Provider: "anthropic", APIKey: "sk-ant-1"})
	viewer := e.ws
	viewer.Role = entities.RoleViewer
	_, err := e.svc.Prepare(ctx, viewer, null.Int{}, "", key, "hi")
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "no cubes") {
		t.Fatalf("viewer without cubes: %v", err)
	}
	if _, err := e.svc.Prepare(ctx, e.ws, null.Int{}, entities.AIModeCubes, key, "hi"); apperr.KindOf(err) != apperr.KindInvalid {
		t.Fatalf("editor in cube mode without cubes: %v", err)
	}
	// The notebook mode doesn't need cubes.
	p, err := e.svc.Prepare(ctx, e.ws, null.Int{}, "", key, "hi")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Abandon(p)
}
