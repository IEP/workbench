package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/notebook"
)

func toolDelta(index int, id, name, args string) string {
	call := map[string]any{"index": index, "function": map[string]any{"arguments": args}}
	if id != "" {
		call["id"] = id
		call["type"] = "function"
		call["function"].(map[string]any)["name"] = name
	}
	return string(mustJSON(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{call}}}}}))
}

func textDelta(text, finish string) string {
	choice := map[string]any{"index": 0, "delta": map[string]any{"content": text}}
	if finish != "" {
		choice["finish_reason"] = finish
	}
	return string(mustJSON(map[string]any{"choices": []any{choice}}))
}

const finishTools = `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`

// messagesOf is the "messages" of a recorded request body.
func messagesOf(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var req struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	return req.Messages
}

func TestToolsStreamAndSurviveAProviderSwitch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.tools.answer = func(c ToolCall, sink Sink) ToolOutput {
		switch c.Name {
		case "run_query":
			if strings.HasPrefix(c.Input["sql"].(string), "CREATE") {
				return ToolOutput{Call: c, Content: "Code: 164. DB::Exception: readonly", Error: true}
			}
			return ToolOutput{Call: c, Content: "count(*)\n2"}
		case "propose_cell":
			sink.Proposal(Proposal{Kind: "sql", Content: c.Input["content"].(string), Title: null.StringFrom(c.Input["title"].(string))})
			return ToolOutput{Call: c, Content: "Shown to the user with an 'Add to notebook' button."}
		case "describe_table":
			return ToolOutput{Call: c, Content: "ai_orders (source, 2 rows)\n  region String\n  amount Int64\n"}
		}
		return ToolOutput{Call: c, Content: "?"}
	}

	// OpenAI-compatible: one round of three tool calls (arguments split across chunks), then the answer.
	e.stub.queue("/v1/chat/completions",
		sse(
			toolDelta(0, "c1", "run_query", `{"sql": "SELECT count(*) `),
			toolDelta(0, "", "", `FROM ai_orders"}`),
			toolDelta(1, "c2", "run_query", `{"sql": "CREATE TABLE ai_evil (x INTEGER)"}`),
			toolDelta(2, "c3", "propose_cell", `{"kind": "sql", "content": "SELECT region, sum(amount) FROM ai_orders GROUP BY region", "title": "Totals"}`),
			finishTools, "[DONE]"),
		sse(textDelta("There are ", ""), textDelta("2 orders.", "stop"), "[DONE]"),
	)
	openai := e.addKey(t, e.ann, NewKey{Provider: "openai_compatible", Model: "local-model", BaseURL: e.stub.URL + "/v1", APIKey: "sk-test-abcd1234"})

	ev, err := e.ask(t, openai, "How many orders?")
	if err != nil {
		t.Fatal(err)
	}
	if got := ev.text.String(); got != "There are |2 orders.|" {
		t.Errorf("text = %q", got)
	}
	if got := strings.Join(ev.tool, "|"); got != "run_query|run_query|propose_cell" {
		t.Errorf("tools = %q", got)
	}
	if got := fmt.Sprint(ev.ok); got != "[true false true]" {
		t.Errorf("ok = %s", got)
	}
	if len(ev.prop) != 1 || ev.prop[0].Title.String != "Totals" {
		t.Errorf("proposals = %+v", ev.prop)
	}

	calls := e.stub.calls("/v1/chat/completions")
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	if got := calls[0].header.Get("Authorization"); got != "Bearer sk-test-abcd1234" {
		t.Errorf("auth = %q", got)
	}
	var first struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
		Tools  []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(calls[0].body, &first)
	if first.Model != "local-model" || !first.Stream || len(first.Tools) != 7 {
		t.Errorf("first request: %s", calls[0].body)
	}
	// The tool results went back to the model: the count, and the refusal of the write.
	msgs := messagesOf(t, calls[1].body)
	if msgs[0]["role"] != "system" {
		t.Errorf("first message: %v", msgs[0])
	}
	var tools []map[string]any
	for _, m := range msgs {
		if m["role"] == "tool" {
			tools = append(tools, m)
		}
	}
	if len(tools) != 3 || tools[0]["content"] != "count(*)\n2" || !strings.HasPrefix(tools[1]["content"].(string), "Error:") ||
		tools[0]["tool_call_id"] != "c1" {
		t.Errorf("tool messages: %v", tools)
	}
	if got := e.tools.calls[0].Input["sql"]; got != "SELECT count(*) FROM ai_orders" {
		t.Errorf("joined arguments: %q", got)
	}

	// Anthropic in the same thread: history is rebuilt from the transcript, then a tool round.
	e.stub.queue("/v1/messages",
		anthropicSSE(
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Let me look."}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-123"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"describe_table","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"table\": \"ai_"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"orders\"}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`),
		anthropicSSE(
			`{"type":"message_start","message":{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"It has region and amount."}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`),
	)
	anthropicKey := e.addKey(t, e.ann, NewKey{Provider: "anthropic", APIKey: "sk-ant-api03-testkey-wxyz"})
	ev, err = e.ask(t, anthropicKey, "What columns does it have?")
	if err != nil {
		t.Fatal(err)
	}
	if got := ev.text.String(); got != "It has region and amount.|" || fmt.Sprint(ev.ok) != "[true]" {
		t.Errorf("anthropic reply: %q %v", got, ev.ok)
	}
	an := e.stub.calls("/v1/messages")
	if len(an) != 2 {
		t.Fatalf("%d anthropic calls", len(an))
	}
	if got := an[0].header.Get("X-Api-Key"); got != "sk-ant-api03-testkey-wxyz" {
		t.Errorf("x-api-key = %q", got)
	}
	if got := an[0].header.Get("Anthropic-Beta"); !strings.Contains(got, "server-side-fallback-2026-07-01") {
		t.Errorf("anthropic-beta = %q", got)
	}
	var req struct {
		Model        string           `json:"model"`
		Messages     []map[string]any `json:"messages"`
		Tools        []map[string]any `json:"tools"`
		Thinking     map[string]any   `json:"thinking"`
		OutputConfig map[string]any   `json:"output_config"`
		Fallbacks    any              `json:"fallbacks"`
	}
	if err := json.Unmarshal(an[0].body, &req); err != nil {
		t.Fatal(err)
	}
	if req.Model != "claude-opus-5-5" || req.Thinking["type"] != "adaptive" || req.OutputConfig["effort"] != "medium" ||
		req.Fallbacks != "default" {
		t.Errorf("request settings: %s", an[0].body)
	}
	if !strings.Contains(string(mustJSON(req.Messages[0])), "How many orders?") || req.Messages[1]["role"] != "assistant" {
		t.Errorf("earlier exchange not carried over: %v", req.Messages)
	}
	if req.Tools[0]["eager_input_streaming"] != true {
		t.Errorf("tools: %v", req.Tools[0])
	}
	last := messagesOf(t, an[1].body)
	results := string(mustJSON(last[len(last)-1]))
	if !strings.Contains(results, "toolu_1") || !strings.Contains(results, "amount") {
		t.Errorf("tool results: %s", results)
	}
	// The assistant turn is replayed exactly, thinking signature included.
	if echoed := string(mustJSON(last[len(last)-2])); !strings.Contains(echoed, `"signature":"sig-123"`) ||
		!strings.Contains(echoed, `"thinking":"Let me look."`) {
		t.Errorf("echoed turn: %s", echoed)
	}

	// The transcript holds both exchanges; reset clears it.
	th, err := e.svc.Thread(ctx, e.ws, null.Int{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(th.Messages) != 4 || th.Messages[1].Proposals[0].Title.String != "Totals" || !th.Messages[1].Tools[1].OK.Valid ||
		th.Messages[1].Tools[1].OK.Bool {
		t.Fatalf("transcript: %+v", th.Messages)
	}
	if err := e.svc.Reset(ctx, e.ws, null.Int{}, ""); err != nil {
		t.Fatal(err)
	}
	if th, _ := e.svc.Thread(ctx, e.ws, null.Int{}, ""); len(th.Messages) != 0 {
		t.Fatalf("after reset: %+v", th)
	}

	// A provider error is an error, without the key.
	e.stub.queue("/v1/chat/completions", reply{
		status: 401, ctype: "application/json",
		body: `{"error":{"message":"Incorrect API key provided: sk-test-abcd1234."}}`,
	})
	_, err = e.ask(t, openai, "Again?")
	if err == nil || strings.Contains(err.Error(), "sk-test-abcd1234") || !strings.Contains(err.Error(), "…1234") ||
		!strings.HasPrefix(err.Error(), "The provider answered 401: Incorrect API key") {
		t.Fatalf("provider error: %v", err)
	}
	// The failed exchange isn't recorded, and the thread is free again.
	if th, _ := e.svc.Thread(ctx, e.ws, null.Int{}, ""); len(th.Messages) != 0 {
		t.Fatalf("failed exchange recorded: %+v", th.Messages)
	}

	if err := e.keys.Delete(ctx, e.ann, openai); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ask(t, openai, "hi"); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("deleted key: %v", err)
	}
}

func TestAnthropicErrorsAreRedacted(t *testing.T) {
	e := newEnv(t)
	e.stub.queue("/v1/messages", reply{
		status: 401, ctype: "application/json",
		body: `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key sk-ant-bad-9876"}}`,
	})
	id := e.addKey(t, e.ann, NewKey{Provider: "anthropic", APIKey: "sk-ant-bad-9876"})
	_, err := e.ask(t, id, "hi")
	if err == nil || err.Error() != "The provider answered 401: invalid x-api-key …9876" {
		t.Fatalf("error: %v", err)
	}
}

func TestCutOffToolCallsAreAnsweredButNotRun(t *testing.T) {
	e := newEnv(t)
	e.stub.queue("/v1/messages",
		anthropicSSE(
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_9","name":"run_query","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"sql\": \"SELECT"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens","stop_sequence":null},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`),
		anthropicSSE(
			`{"type":"message_start","message":{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`),
	)
	id := e.addKey(t, e.ann, NewKey{Provider: "anthropic", APIKey: "sk-ant-1"})
	ev, err := e.ask(t, id, "Count them")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.tools.calls) != 0 || len(ev.tool) != 0 || fmt.Sprint(ev.note) != "[The answer was cut off (output limit reached).]" {
		t.Fatalf("cut-off call ran: %v %v %v", e.tools.calls, ev.tool, ev.note)
	}
	// The next request replays the cut-off call with its "not run" result.
	if _, err := e.ask(t, id, "Go on"); err != nil {
		t.Fatal(err)
	}
	an := e.stub.calls("/v1/messages")
	body := string(an[1].body)
	if !strings.Contains(body, `"toolu_9"`) || !strings.Contains(body, "Not run: the reply was cut off.") {
		t.Fatalf("replay: %s", body)
	}
}

func TestFallbackDropsTheDeclinedAttempt(t *testing.T) {
	e := newEnv(t)
	e.stub.queue("/v1/messages",
		anthropicSSE(
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_declined","name":"list_tables","input":{}}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"fallback","from":{"model":"claude-opus-5-5"},"to":{"model":"claude-sonnet-5-5"},"trigger":{"type":"refusal"}}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"Here you go."}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`),
		anthropicSSE(
			`{"type":"message_start","message":{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`),
	)
	id := e.addKey(t, e.ann, NewKey{Provider: "anthropic", APIKey: "sk-ant-1"})
	ev, err := e.ask(t, id, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.tools.calls) != 0 || fmt.Sprint(ev.note) != "[The requested model declined; claude-sonnet-5-5 answered instead.]" {
		t.Fatalf("calls %v, notices %v", e.tools.calls, ev.note)
	}
	if _, err := e.ask(t, id, "again"); err != nil {
		t.Fatal(err)
	}
	body := string(e.stub.calls("/v1/messages")[1].body)
	if strings.Contains(body, "toolu_declined") || !strings.Contains(body, `"fallback"`) || !strings.Contains(body, "Here you go.") {
		t.Fatalf("replayed history: %s", body)
	}
}

func TestToolRoundsAreLimited(t *testing.T) {
	e := newEnv(t)
	e.cfg.LLM.MaxToolRounds = 2
	e.stub.queue("/v1/chat/completions", sse(toolDelta(0, "c1", "list_tables", "{}"), finishTools, "[DONE]"))
	id := e.addKey(t, e.ann, NewKey{Provider: "openai_compatible", Model: "m", BaseURL: e.stub.URL + "/v1", APIKey: "k"})
	ev, err := e.ask(t, id, "loop")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.tools.calls) != 2 || fmt.Sprint(ev.note) != "[Stopped after 2 tool rounds.]" {
		t.Fatalf("calls %d, notices %v", len(e.tools.calls), ev.note)
	}
}

func TestOneReplyAtATimePerThread(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.addKey(t, e.ann, NewKey{Provider: "anthropic", APIKey: "sk-ant-1"})
	p, err := e.svc.Prepare(ctx, e.ws, null.Int{}, "", id, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Prepare(ctx, e.ws, null.Int{}, "", id, "hi"); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("second reply: %v", err)
	}
	// Another user's thread isn't blocked.
	bob := e.ws
	bob.UserID = e.bob
	bobKey := e.addKey(t, e.bob, NewKey{Provider: "anthropic", APIKey: "sk-ant-2"})
	if _, err := e.svc.Prepare(ctx, bob, null.Int{}, "", bobKey, "hi"); err != nil {
		t.Fatal(err)
	}
	// Nor can one use someone else's key.
	if _, err := e.svc.Prepare(ctx, bob, null.Int{}, "", id, "hi"); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("someone else's key: %v", err)
	}
	e.svc.Abandon(p)
	if _, err := e.svc.Prepare(ctx, e.ws, null.Int{}, "", id, "hi"); err != nil {
		t.Fatalf("after abandon: %v", err)
	}
	for _, msg := range []string{" ", strings.Repeat("x", 20_001)} {
		if _, err := e.svc.Prepare(ctx, bob, null.Int{}, "", bobKey, msg); apperr.KindOf(err) != apperr.KindInvalid {
			t.Errorf("message %d chars: %v", len(msg), err)
		}
	}
}

func TestPinnedAddressAndNoRedirects(t *testing.T) {
	e := newEnv(t)
	// A name nobody's DNS knows: the request can only arrive by dialing the checked address.
	e.keys.lookup = lookupTo("127.0.0.1")
	port := e.stub.URL[strings.LastIndex(e.stub.URL, ":")+1:]
	base := "http://llm.pinned.test:" + port + "/v1"
	e.stub.queue("/v1/chat/completions", sse(textDelta("pinned", "stop"), "[DONE]"))
	id := e.addKey(t, e.ann, NewKey{Provider: "openai_compatible", Model: "m", BaseURL: base, APIKey: "k"})
	ev, err := e.ask(t, id, "hi")
	if err != nil {
		t.Fatal(err)
	}
	calls := e.stub.calls("/v1/chat/completions")
	if ev.text.String() != "pinned|" || calls[0].host != "llm.pinned.test:"+port {
		t.Fatalf("text %q, host %q", ev.text.String(), calls[0].host)
	}

	e.stub.queue("/v1/chat/completions", reply{status: 302, ctype: "text/plain", header: map[string]string{"Location": "/elsewhere"}})
	e.stub.queue("/elsewhere", sse(textDelta("followed", "stop"), "[DONE]"))
	if _, err := e.ask(t, id, "again"); err == nil || err.Error() != "The provider answered 302" {
		t.Fatalf("redirect: %v", err)
	}
	if n := len(e.stub.calls("/elsewhere")); n != 0 {
		t.Fatalf("redirect followed %d times", n)
	}
}

func TestNotebookContext(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nb, err := e.svc.notebooks.Create(ctx, e.ws, "Q1", null.Int{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.notebooks.Update(ctx, e.ws, nb.ID, null.String{}, map[string]string{"region": "North"}, true); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.withContext(ctx, e.ws, null.IntFrom(nb.ID), "hi")
	if err != nil {
		t.Fatal(err)
	}
	want := "The notebook currently has these cells:\nQuery parameters ({name:Type} placeholders; your run_query doesn't fill " +
		"them, so write these values into the SQL you run):\n  region = North\n\nhi"
	if got != want {
		t.Fatalf("context:\n%s\nwant:\n%s", got, want)
	}
	if _, err := e.svc.Thread(ctx, e.ws, null.IntFrom(nb.ID+100), ""); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("unknown notebook: %v", err)
	}
}

func TestSummary(t *testing.T) {
	tests := []struct{ in, want string }{
		{"count(*)\n2", "count(*) (+1 lines)"},
		{"  one line  ", "one line"},
		{strings.Repeat("a", 150), strings.Repeat("a", 140) + "…"},
	}
	for _, tt := range tests {
		if got := summary(tt.in); got != tt.want {
			t.Errorf("summary(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNotebookContextNamesCellReads(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour},
	}
	engine := duck.New(cfg, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	e.svc.chains = notebook.NewChains(engine, e.svc.notebooks)
	nb, err := e.svc.notebooks.Create(ctx, e.ws, "Chain", null.Int{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []notebook.NewCell{
		{Kind: entities.CellSQL, Name: null.StringFrom("paid"), Content: "SELECT 1 AS x"},
		{Kind: entities.CellSQL, Content: "SELECT * FROM paid"},
	} {
		if _, err := e.svc.notebooks.AddCell(ctx, e.ws, nb.ID, c); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.svc.withContext(ctx, e.ws, null.IntFrom(nb.ID), "hi")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "[1 sql, read as paid] SELECT 1 AS x\n[2 sql; reads paid] SELECT * FROM paid\n") ||
		!strings.Contains(got, "put the cells they read in their WITH") {
		t.Errorf("context:\n%s", got)
	}
}
