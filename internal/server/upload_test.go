package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

// The upload endpoint on an embedded workspace database: the file streams into a draft and the answer
// is its preview as protobuf JSON; errors are {"error", "code"}.
func TestUpload(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		Mode:    config.ModeSingle,
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60},
		Query:   config.Query{MaxResultRows: 1000, MaxExecutionTimeSeconds: 30},
		Imports: config.Imports{DraftTTL: time.Hour, MaxUploadBytes: 64, XlsxMaxUncompressedBytes: 1 << 20},
	}
	log := slog.New(slog.DiscardHandler)
	engine := duck.New(cfg, log)
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users, workspaces, connections := store.NewUserRepo(db), store.NewWorkspaceRepo(db), store.NewConnectionRepo(db)
	uid, err := users.Create(ctx, entities.User{Username: "ann", DisplayName: "Ann", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	id, err := workspaces.Create(ctx, entities.Workspace{Slug: "t", Name: "Test", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.PutMembership(ctx, entities.Membership{WorkspaceID: id, UserID: uid, Role: entities.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	sources := store.NewDataSourceRepo(db)
	box := auth.NewSecretBox(cfg, log)
	importer := remote.NewImporter(engine, box, cfg, ingest.AddressRule(cfg))
	imports := ingest.NewService(engine, workspace.NewTableLocks(), db.Tx(), store.NewImportDraftRepo(db), sources,
		analysis.NewCatalog(engine, sources, store.NewAnalysisRepo(db), store.NewCubeRepo(db), store.NewTableNoteRepo(db), store.NewReferenceRepo(db)), ingest.NewStaging(cfg, engine), importer,
		remote.NewConnections(importer, box, connections, sources), cfg, log)
	route := NewUploadRoute(workspace.NewService(db.Tx(), workspaces, users, engine, log), imports, log)
	mux := http.NewServeMux()
	mux.Handle(route.Pattern, route.Handler)

	post := func(caller entities.Caller, ws int64, field, content string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("other", "ignored")
		part, _ := mw.CreateFormFile(field, "x.csv")
		_, _ = part.Write([]byte(content))
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/uploads", ws), &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req = req.WithContext(auth.WithCaller(req.Context(), caller))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	errorOf := func(rec *httptest.ResponseRecorder) string {
		var e struct{ Error string }
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		return e.Error
	}

	ann := entities.Caller{UserID: uid, Username: "ann"}
	rec := post(ann, id, "file", "a,b\n1,x\n")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var p v1.ImportPreview
	if err := protojson.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.DraftId == "" || p.Format != "csv" || len(p.Columns) != 2 {
		t.Fatalf("%v %s", err, rec.Body)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"sizeBytes":"8"`)) {
		t.Fatalf("int64 as string, camelCase: %s", rec.Body)
	}

	if rec := post(ann, id, "file", string(bytes.Repeat([]byte("a\n"), 40))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large: %d %s", rec.Code, rec.Body)
	}
	if rec := post(ann, id, "upload", "a\n1\n"); rec.Code != http.StatusBadRequest || errorOf(rec) != "file is required" {
		t.Fatalf("no file: %d %s", rec.Code, rec.Body)
	}
	if rec := post(ann, id+1, "file", "a\n1\n"); rec.Code != http.StatusNotFound {
		t.Fatalf("other workspace: %d %s", rec.Code, rec.Body)
	}
	if rec := post(entities.Caller{UserID: uid, RoleCap: entities.RoleViewer}, id, "file", "a\n1\n"); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only token: %d %s", rec.Code, rec.Body)
	}
}
