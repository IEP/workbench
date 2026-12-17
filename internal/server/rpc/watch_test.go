package rpc

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/live"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

// Every RPC that may write is either published or deliberately not: a new RPC must choose.
func TestEveryWriteIsMapped(t *testing.T) {
	files := []protoreflect.FileDescriptor{
		v1.File_workbench_v1_analysis_proto, v1.File_workbench_v1_assistant_proto, v1.File_workbench_v1_auth_proto,
		v1.File_workbench_v1_catalog_proto, v1.File_workbench_v1_cube_proto, v1.File_workbench_v1_import_proto,
		v1.File_workbench_v1_notebook_proto, v1.File_workbench_v1_query_proto, v1.File_workbench_v1_workspace_proto,
	}
	for _, f := range files {
		for i := range f.Services().Len() {
			s := f.Services().Get(i)
			for j := range s.Methods().Len() {
				m := s.Methods().Get(j)
				procedure := "/" + string(s.FullName()) + "/" + string(m.Name())
				opts, _ := m.Options().(*descriptorpb.MethodOptions)
				readOnly := opts.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
				_, published := changeTopics[procedure]
				switch {
				case readOnly && (published || noChanges[procedure]):
					t.Errorf("%s has no side effects: drop it from changeTopics/noChanges", procedure)
				case !readOnly && published == noChanges[procedure]:
					t.Errorf("%s writes: add it to exactly one of changeTopics and noChanges", procedure)
				}
			}
		}
	}
}

func TestWatchWorkspaceStreamsChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	log := slog.New(slog.DiscardHandler)
	users, wsRepo := store.NewUserRepo(db), store.NewWorkspaceRepo(db)
	now := entities.Now()
	ann, _ := users.Create(ctx, entities.User{Username: "ann", CreatedAt: now})
	eve, _ := users.Create(ctx, entities.User{Username: "eve", CreatedAt: now})
	ws, err := wsRepo.Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.PutMembership(ctx, entities.Membership{WorkspaceID: ws, UserID: ann, Role: entities.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	wss := workspace.NewService(db.Tx(), wsRepo, users, nil, log)
	access := NewAccess(wss)
	notebooks := notebook.NewService(db.Tx(), store.NewNotebookRepo(db), store.NewCellRepo(db), store.NewRevisionRepo(db),
		store.NewFolderRepo(db), users)
	hub := live.NewHub()

	mux := http.NewServeMux()
	opts := connect.WithInterceptors(ErrorInterceptor(log), ChangeInterceptor(hub))
	// Heartbeats often, so the access re-check below happens soon.
	wh := NewWorkspaceHandler(access, wss, nil, nil, hub)
	wh.heartbeat = 20 * time.Millisecond
	for _, s := range []Service{
		wh,
		NewNotebookHandler(access, notebooks, nil, nil, nil),
	} {
		path, h := s.Mount(opts)
		mux.Handle(path, h)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.Header.Get("X-User"), 10, 64)
		mux.ServeHTTP(w, r.WithContext(auth.WithCaller(r.Context(), entities.Caller{UserID: id})))
	}))
	t.Cleanup(srv.Close)
	wsClient := workbenchv1connect.NewWorkspaceServiceClient(srv.Client(), srv.URL)
	nbClient := workbenchv1connect.NewNotebookServiceClient(srv.Client(), srv.URL)
	as := func(user int64, client string, r connect.AnyRequest) {
		r.Header().Set("X-User", strconv.FormatInt(user, 10))
		if client != "" {
			r.Header().Set(ClientHeader, client)
		}
	}

	// A non-member can't watch.
	req := connect.NewRequest(&v1.WatchWorkspaceRequest{WorkspaceId: ws})
	as(eve, "", req)
	denied, err := wsClient.WatchWorkspace(ctx, req)
	if err == nil {
		denied.Receive()
		err = denied.Err()
	}
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("non-member watch: %v", err)
	}

	req = connect.NewRequest(&v1.WatchWorkspaceRequest{WorkspaceId: ws})
	as(ann, "", req)
	stream, err := wsClient.WatchWorkspace(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if !stream.Receive() || stream.Msg().GetHeartbeat() == nil {
		t.Fatalf("first message should be a heartbeat: %v", stream.Err())
	}
	// The next change, past heartbeats.
	next := func() *v1.WatchWorkspaceResponse {
		t.Helper()
		for stream.Receive() {
			if stream.Msg().GetHeartbeat() == nil {
				return stream.Msg()
			}
		}
		t.Fatalf("stream ended: %v", stream.Err())
		return nil
	}

	// A change made by another client (the CLI) reaches the watcher, with its origin.
	create := connect.NewRequest(&v1.CreateNotebookRequest{WorkspaceId: ws, Title: new("From the CLI")})
	as(ann, "cli-1", create)
	created, err := nbClient.CreateNotebook(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	c := next().GetChange()
	if c == nil || len(c.Topics) != 1 || c.Topics[0] != v1.WorkspaceTopic_WORKSPACE_TOPIC_NOTEBOOKS || c.Origin != "cli-1" {
		t.Fatalf("create: %v", c)
	}

	nbID := created.Msg.Notebook.Id
	add := connect.NewRequest(&v1.AddCellRequest{WorkspaceId: ws, NotebookId: nbID, Kind: v1.CellKind_CELL_KIND_MARKDOWN})
	as(ann, "", add)
	if _, err := nbClient.AddCell(ctx, add); err != nil {
		t.Fatal(err)
	}
	c = next().GetChange()
	if c.GetNotebookId() != nbID || c.Origin != "" {
		t.Fatalf("add cell: %v", c)
	}

	// A failed write publishes nothing; the next message is the following write's.
	bad := connect.NewRequest(&v1.AddCellRequest{WorkspaceId: ws, NotebookId: nbID + 100, Kind: v1.CellKind_CELL_KIND_MARKDOWN})
	as(ann, "", bad)
	if _, err := nbClient.AddCell(ctx, bad); err == nil {
		t.Fatal("adding to a missing notebook should fail")
	}
	rename := connect.NewRequest(&v1.UpdateNotebookRequest{WorkspaceId: ws, NotebookId: nbID, Title: new("Renamed")})
	as(ann, "", rename)
	if _, err := nbClient.UpdateNotebook(ctx, rename); err != nil {
		t.Fatal(err)
	}
	if c = next().GetChange(); c.GetNotebookId() != nbID {
		t.Fatalf("after a failed write: %v", c)
	}

	// A member removed while watching is found out at the next heartbeat.
	req = connect.NewRequest(&v1.WatchWorkspaceRequest{WorkspaceId: ws})
	as(ann, "", req)
	short, err := wsClient.WatchWorkspace(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = short.Close() }()
	if !short.Receive() || short.Msg().GetHeartbeat() == nil {
		t.Fatalf("first message: %v", short.Err())
	}
	if err := wsRepo.DeleteMembership(ctx, ws, ann); err != nil {
		t.Fatal(err)
	}
	for short.Receive() {
		if short.Msg().GetHeartbeat() == nil {
			t.Fatalf("unexpected %v", short.Msg())
		}
	}
	if connect.CodeOf(short.Err()) != connect.CodeNotFound {
		t.Fatalf("after removal: %v", short.Err())
	}

	// Changes coming faster than heartbeats don't put the check off: a busy workspace still ends a
	// former member's stream.
	if err := wsRepo.PutMembership(ctx, entities.Membership{WorkspaceID: ws, UserID: ann, Role: entities.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	req = connect.NewRequest(&v1.WatchWorkspaceRequest{WorkspaceId: ws})
	as(ann, "", req)
	busy, err := wsClient.WatchWorkspace(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	if !busy.Receive() {
		t.Fatal(busy.Err())
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
				hub.Publish(live.Change{WorkspaceID: ws, Topics: []live.Topic{live.Data}})
			}
		}
	}()
	if err := wsRepo.DeleteMembership(ctx, ws, ann); err != nil {
		t.Fatal(err)
	}
	for busy.Receive() {
	}
	if connect.CodeOf(busy.Err()) != connect.CodeNotFound {
		t.Fatalf("busy stream after removal: %v", busy.Err())
	}

	// Closing the hub (server shutdown) ends the stream.
	if err := wsRepo.PutMembership(ctx, entities.Membership{WorkspaceID: ws, UserID: ann, Role: entities.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	req = connect.NewRequest(&v1.WatchWorkspaceRequest{WorkspaceId: ws})
	as(ann, "", req)
	if stream, err = wsClient.WatchWorkspace(ctx, req); err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	hub.Close()
	for stream.Receive() {
		if stream.Msg().GetHeartbeat() == nil {
			t.Fatalf("change after hub closed: %v", stream.Msg())
		}
	}
	if connect.CodeOf(stream.Err()) != connect.CodeUnavailable {
		t.Fatalf("end: %v", stream.Err())
	}
}
