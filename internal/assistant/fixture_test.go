package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/registry"
	"github.com/IEP/workbench/internal/search"
	"github.com/IEP/workbench/internal/store"
)

// stub stands in for the providers: each path answers from a queue of canned responses (the last one
// repeats) and every request is recorded.
type stub struct {
	*httptest.Server
	mu       sync.Mutex
	replies  map[string][]reply
	requests []recorded
}

type reply struct {
	status int
	ctype  string
	body   string
	header map[string]string
}

type recorded struct {
	path   string
	host   string
	header http.Header
	body   []byte
}

func newStub(t *testing.T) *stub {
	s := &stub{replies: map[string][]reply{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, recorded{path: r.URL.Path, host: r.Host, header: r.Header.Clone(), body: body})
		q := s.replies[r.URL.Path]
		var rep reply
		switch {
		case len(q) == 0:
			rep = reply{status: 404, ctype: "application/json", body: `{"error":{"message":"no stub"}}`}
		case len(q) == 1:
			rep = q[0]
		default:
			rep, s.replies[r.URL.Path] = q[0], q[1:]
		}
		s.mu.Unlock()
		for k, v := range rep.header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", rep.ctype)
		w.WriteHeader(rep.status)
		_, _ = io.WriteString(w, rep.body)
	}))
	t.Cleanup(s.Close)
	return s
}

// queue replaces what path answers next.
func (s *stub) queue(path string, replies ...reply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies[path] = replies
}

func (s *stub) calls(path string) []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []recorded
	for _, r := range s.requests {
		if r.path == path {
			out = append(out, r)
		}
	}
	return out
}

func sse(data ...string) reply {
	var sb strings.Builder
	for _, d := range data {
		sb.WriteString("data: " + d + "\n\n")
	}
	return reply{status: 200, ctype: "text/event-stream", body: sb.String()}
}

// anthropicSSE names each event after its JSON type, as the API does.
func anthropicSSE(events ...string) reply {
	var sb strings.Builder
	for _, e := range events {
		var head struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(e), &head)
		sb.WriteString("event: " + head.Type + "\ndata: " + e + "\n\n")
	}
	return reply{status: 200, ctype: "text/event-stream", body: sb.String()}
}

// fakeTools answers tool calls with canned text instead of querying the database.
type fakeTools struct {
	mu     sync.Mutex
	calls  []ToolCall
	answer func(call ToolCall, sink Sink) ToolOutput
	// The workspace has cubes: the cube tools are offered too.
	cubes bool
}

func (f *fakeTools) Specs() []ToolSpec {
	if f.cubes {
		return (&Tools{cubes: &cube.Service{}, search: &search.Service{}, registry: &registry.Service{}}).Specs()
	}
	return (&Tools{search: &search.Service{}}).Specs()
}

func (f *fakeTools) HasCubes(context.Context, entities.WorkspaceAccess) (bool, error) {
	return f.cubes, nil
}

func (f *fakeTools) Run(_ context.Context, _ entities.WorkspaceAccess, call ToolCall, sink Sink) (ToolOutput, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	if call.Input == nil {
		return ToolOutput{Call: call, Content: "INVALID_JSON", Error: true}, nil
	}
	return f.answer(call, sink), nil
}

type env struct {
	cfg   *config.Config
	db    *store.DB
	keys  *Keys
	svc   *Service
	tools *fakeTools
	stub  *stub
	ann   int64
	bob   int64
	ws    entities.WorkspaceAccess
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e := &env{stub: newStub(t), db: db}
	e.cfg = &config.Config{
		Mode:      config.ModeMulti,
		SecretKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		LLM: config.LLM{
			MaxToolRounds: 10, AnthropicBaseURL: e.stub.URL,
			// The stub listens on loopback.
			AllowPrivateBaseURLs: null.BoolFrom(true),
		},
	}
	now := entities.Now()
	users := store.NewUserRepo(db)
	if e.ann, err = users.Create(ctx, entities.User{Username: "ann", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if e.bob, err = users.Create(ctx, entities.User{Username: "bob", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	wsID, err := store.NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	e.ws = entities.WorkspaceAccess{Workspace: entities.Workspace{ID: wsID}, UserID: e.ann, Role: entities.RoleEditor}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.keys = NewKeys(db.Tx(), store.NewProviderKeyRepo(db), auth.NewSecretBox(e.cfg, log), e.cfg)
	notebooks := notebook.NewService(db.Tx(), store.NewNotebookRepo(db), store.NewCellRepo(db), store.NewRevisionRepo(db),
		store.NewFolderRepo(db), users)
	e.tools = &fakeTools{answer: func(c ToolCall, _ Sink) ToolOutput { return ToolOutput{Call: c, Content: "ok"} }}
	e.svc = &Service{
		tx: db.Tx(), threads: store.NewAIThreadRepo(db), notebooks: notebooks, keys: e.keys, tools: e.tools,
		cfg: e.cfg, busy: map[int64]time.Time{},
	}
	return e
}

func (e *env) addKey(t *testing.T, userID int64, k NewKey) int64 {
	t.Helper()
	pk, err := e.keys.Create(context.Background(), userID, k)
	if err != nil {
		t.Fatal(err)
	}
	return pk.ID
}

// events collects what a reply streamed.
type events struct {
	mu   sync.Mutex
	list []string
	text strings.Builder
	tool []string
	ok   []bool
	prop []Proposal
	note []string
	cube []string
}

func (s *events) add(e string) { s.list = append(s.list, e) }
func (s *events) Text(d string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add("text")
	s.text.WriteString(d + "|")
}

func (s *events) Tool(name string, _ map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add("tool")
	s.tool = append(s.tool, name)
}

func (s *events) ToolResult(_ string, ok bool, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add("tool_result")
	s.ok = append(s.ok, ok)
}

func (s *events) Proposal(p Proposal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add("proposal")
	s.prop = append(s.prop, p)
}

func (s *events) Notice(n string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add("notice")
	s.note = append(s.note, n)
}

func (s *events) CubeQuery(q string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add("cube_query")
	s.cube = append(s.cube, q)
}

// ask runs one reply in the free-standing thread.
func (e *env) ask(t *testing.T, keyID int64, text string) (*events, error) {
	t.Helper()
	ctx := context.Background()
	p, err := e.svc.Prepare(ctx, e.ws, null.Int{}, "", keyID, text)
	if err != nil {
		return nil, err
	}
	ev := &events{}
	return ev, e.svc.Run(ctx, p, ev)
}

// lookupTo resolves every name to ip.
func lookupTo(ip string) lookupFunc {
	return func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
	}
}
