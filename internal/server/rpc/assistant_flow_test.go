package rpc

import (
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/assistant"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

// anthropicReplies answers /v1/messages from a queue of event streams (the last one repeats).
func anthropicReplies(t *testing.T, replies ...string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		body := replies[0]
		if len(replies) > 1 {
			replies = replies[1:]
		}
		if strings.HasPrefix(body, "{") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func events(lines ...string) string {
	var sb strings.Builder
	for _, l := range lines {
		typ := l[len(`{"type":"`):]
		typ = typ[:strings.IndexByte(typ, '"')]
		sb.WriteString("event: " + typ + "\ndata: " + l + "\n\n")
	}
	return sb.String()
}

const msgStart = `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}}`

func TestAssistantOverConnect(t *testing.T) {
	ctx := context.Background()
	llm := anthropicReplies(t,
		events(msgStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"propose_cell","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"kind\":\"sql\",\"content\":\"SELECT 1\",\"title\":\"One\"}"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":1}}`,
			`{"type":"message_stop"}`),
		events(msgStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Done."}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`,
			`{"type":"message_stop"}`),
		`{"type":"error","error":{"type":"authentication_error","message":"bad key sk-ant-api03-flow-wxyz"}}`,
	)

	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := &config.Config{
		Mode: config.ModeMulti, SecretKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		LLM: config.LLM{MaxToolRounds: 10, AnthropicBaseURL: llm.URL},
	}
	log := slog.New(slog.DiscardHandler)
	users, wsRepo := store.NewUserRepo(db), store.NewWorkspaceRepo(db)
	now := entities.Now()
	ann, _ := users.Create(ctx, entities.User{Username: "ann", CreatedAt: now})
	bob, _ := users.Create(ctx, entities.User{Username: "bob", CreatedAt: now})
	ws, err := wsRepo.Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.PutMembership(ctx, entities.Membership{WorkspaceID: ws, UserID: ann, Role: entities.RoleEditor}); err != nil {
		t.Fatal(err)
	}

	keys := assistant.NewKeys(db.Tx(), store.NewProviderKeyRepo(db), auth.NewSecretBox(cfg, log), cfg)
	notebooks := notebook.NewService(db.Tx(), store.NewNotebookRepo(db), store.NewCellRepo(db), store.NewRevisionRepo(db),
		store.NewFolderRepo(db), users)
	// A sql proposal never reaches the database.
	svc := assistant.NewService(db.Tx(), store.NewAIThreadRepo(db), notebooks, nil, keys, assistant.NewTools(nil, nil, nil, nil, nil, nil, nil), cfg)
	access := NewAccess(workspace.NewService(db.Tx(), wsRepo, users, nil, slog.New(slog.DiscardHandler)))

	mux := http.NewServeMux()
	opts := connect.WithInterceptors(ErrorInterceptor(log))
	for _, s := range []Service{
		NewAssistantHandler(access, svc, log),
		newAccountService(NewAccountHandler(cfg, nil, nil), NewProviderKeyHandler(keys)),
	} {
		path, h := s.Mount(opts)
		mux.Handle(path, h)
	}
	// The test's caller: X-User (an id) and X-Scope (a token's scope, if any).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.Header.Get("X-User"), 10, 64)
		c := entities.Caller{UserID: id}
		if s := r.Header.Get("X-Scope"); s != "" {
			c.ViaToken, c.RoleCap = true, entities.TokenScope(s).RoleCap()
		}
		mux.ServeHTTP(w, r.WithContext(auth.WithCaller(r.Context(), c)))
	}))
	t.Cleanup(srv.Close)
	accounts := workbenchv1connect.NewAccountServiceClient(srv.Client(), srv.URL)
	asst := workbenchv1connect.NewAssistantServiceClient(srv.Client(), srv.URL)
	as := func(user int64, scope string) func(connect.AnyRequest) {
		return func(r connect.AnyRequest) {
			r.Header().Set("X-User", strconv.FormatInt(user, 10))
			if scope != "" {
				r.Header().Set("X-Scope", scope)
			}
		}
	}
	req := func(m *v1.AskRequest, who func(connect.AnyRequest)) *connect.Request[v1.AskRequest] {
		r := connect.NewRequest(m)
		who(r)
		return r
	}
	// ask collects the events of a reply, or the error before it started.
	ask := func(r *connect.Request[v1.AskRequest]) ([]*v1.AskResponse, error) {
		st, err := asst.Ask(ctx, r)
		if err != nil {
			return nil, err
		}
		var out []*v1.AskResponse
		for st.Receive() {
			out = append(out, st.Msg())
		}
		if err := st.Err(); err != nil {
			_ = st.Close()
			return out, err
		}
		return out, st.Close()
	}

	add := connect.NewRequest(&v1.AddProviderKeyRequest{Provider: "anthropic", ApiKey: "sk-ant-api03-flow-wxyz"})
	as(ann, "")(add)
	added, err := accounts.AddProviderKey(ctx, add)
	if err != nil {
		t.Fatal(err)
	}
	key := added.Msg.Key
	list := connect.NewRequest(&v1.ListProviderKeysRequest{})
	as(ann, "")(list)
	listed, err := accounts.ListProviderKeys(ctx, list)
	if err != nil || len(listed.Msg.Keys) != 1 || listed.Msg.Keys[0].KeyLast4 != "wxyz" || strings.Contains(listed.Msg.String(), "flow") {
		t.Fatalf("keys: %v, %v", listed, err)
	}
	list = connect.NewRequest(&v1.ListProviderKeysRequest{})
	as(ann, "admin")(list)
	if _, err := accounts.ListProviderKeys(ctx, list); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("keys through a token: %v", err)
	}

	// Errors before the reply are ordinary RPC errors.
	tests := []struct {
		name string
		r    *connect.Request[v1.AskRequest]
		code connect.Code
	}{
		{"someone else's key", req(&v1.AskRequest{WorkspaceId: ws, KeyId: key.Id, Message: "hi"}, as(bob, "")), connect.CodeNotFound},
		{"unknown key", req(&v1.AskRequest{WorkspaceId: ws, KeyId: key.Id + 9, Message: "hi"}, as(ann, "")), connect.CodeNotFound},
		{"read token", req(&v1.AskRequest{WorkspaceId: ws, KeyId: key.Id, Message: "hi"}, as(ann, "read")), connect.CodePermissionDenied},
		{"empty message", req(&v1.AskRequest{WorkspaceId: ws, KeyId: key.Id, Message: ""}, as(ann, "")), connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		evs, err := ask(tt.r)
		if connect.CodeOf(err) != tt.code || len(evs) != 0 {
			t.Errorf("%s: %v (%d events), want %v", tt.name, err, len(evs), tt.code)
		}
	}

	// An editor's assistant proposes cells.
	evs, err := ask(req(&v1.AskRequest{WorkspaceId: ws, KeyId: key.Id, Message: "Make a cell"}, as(ann, "write")))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range evs {
		switch ev := e.Event.(type) {
		case *v1.AskResponse_Tool:
			kinds = append(kinds, "tool:"+ev.Tool.Name+":"+ev.Tool.Input.GetStructValue().Fields["title"].GetStringValue())
		case *v1.AskResponse_ToolResult:
			kinds = append(kinds, "tool_result:"+strconv.FormatBool(ev.ToolResult.Ok))
		case *v1.AskResponse_Proposal:
			kinds = append(kinds, "proposal:"+ev.Proposal.GetTitle())
		case *v1.AskResponse_Text:
			kinds = append(kinds, "text:"+ev.Text)
		case *v1.AskResponse_Done:
			kinds = append(kinds, "done")
		default:
			kinds = append(kinds, "other:"+e.String())
		}
	}
	if got := strings.Join(kinds, " "); got != "tool:propose_cell:One proposal:One tool_result:true text:Done. done" {
		t.Fatalf("events: %s", got)
	}

	// A provider failure is the last event, without the key.
	evs, err = ask(req(&v1.AskRequest{WorkspaceId: ws, KeyId: key.Id, Message: "again"}, as(ann, "")))
	if err != nil || len(evs) == 0 {
		t.Fatalf("failed reply: %v", err)
	}
	last := evs[len(evs)-1].GetError()
	if last != "The provider answered 401: bad key …wxyz" {
		t.Fatalf("error event: %q", last)
	}

	get := connect.NewRequest(&v1.GetThreadRequest{WorkspaceId: ws})
	as(ann, "")(get)
	th, err := asst.GetThread(ctx, get)
	if err != nil {
		t.Fatal(err)
	}
	msgs := th.Msg.Thread.Messages
	if len(msgs) != 2 || msgs[1].Tools[0].GetOk() != true || msgs[1].Proposals[0].GetTitle() != "One" || msgs[1].Text != "Done." {
		t.Fatalf("thread: %v", th.Msg)
	}
	other := connect.NewRequest(&v1.GetThreadRequest{WorkspaceId: ws})
	as(bob, "")(other)
	if _, err := asst.GetThread(ctx, other); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("non-member: %v", err)
	}
	reset := connect.NewRequest(&v1.ResetThreadRequest{WorkspaceId: ws})
	as(ann, "")(reset)
	if _, err := asst.ResetThread(ctx, reset); err != nil {
		t.Fatal(err)
	}
	get = connect.NewRequest(&v1.GetThreadRequest{WorkspaceId: ws})
	as(ann, "")(get)
	if th, err := asst.GetThread(ctx, get); err != nil || len(th.Msg.Thread.Messages) != 0 {
		t.Fatalf("after reset: %v, %v", th, err)
	}

	// As a viewer, ann gets cube-only mode whatever she asks for; the workspace has no cubes, so she's told.
	if err := wsRepo.PutMembership(ctx, entities.Membership{WorkspaceID: ws, UserID: ann, Role: entities.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	evs, err = ask(req(&v1.AskRequest{WorkspaceId: ws, KeyId: key.Id, Message: "hi", Mode: v1.AssistantMode_ASSISTANT_MODE_NOTEBOOK}, as(ann, "")))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "no cubes") || len(evs) != 0 {
		t.Fatalf("viewer without cubes: %v (%d events)", err, len(evs))
	}
	get = connect.NewRequest(&v1.GetThreadRequest{WorkspaceId: ws, Mode: v1.AssistantMode_ASSISTANT_MODE_NOTEBOOK})
	as(ann, "")(get)
	if th, err := asst.GetThread(ctx, get); err != nil || th.Msg.Thread.Mode != v1.AssistantMode_ASSISTANT_MODE_CUBES {
		t.Fatalf("viewer thread: %v, %v", th, err)
	}

	del := connect.NewRequest(&v1.DeleteProviderKeyRequest{Id: key.Id})
	as(bob, "")(del)
	if _, err := accounts.DeleteProviderKey(ctx, del); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("delete someone else's key: %v", err)
	}
}
