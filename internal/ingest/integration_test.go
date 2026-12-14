package ingest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/ingest/tabular"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

// env is a workspace on a temporary DuckDB engine with a fresh metadata store.
type env struct {
	ctx     context.Context
	engine  *duck.Engine
	access  entities.WorkspaceAccess
	imports *Service
	sources *store.DataSourceRepo
	conns   *store.ConnectionRepo
	staging *Staging
	cfg     *config.Config
}

func setup(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	cfg := &config.Config{
		DataDir:   t.TempDir(),
		SecretKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		DuckDB: config.DuckDB{
			MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 120,
			ExtensionDir: os.Getenv("WORKBENCH_TEST_EXTENSION_DIR"),
		},
		Imports: config.Imports{DraftTTL: time.Hour, MaxUploadBytes: 64 << 20, XlsxMaxUncompressedBytes: 256 << 20},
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
	ws := entities.Workspace{Slug: "t", Name: "Test", CreatedAt: entities.Now()}
	if ws.ID, err = workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := workspaces.PutMembership(ctx, entities.Membership{WorkspaceID: ws.ID, UserID: uid, Role: entities.RoleOwner}); err != nil {
		t.Fatal(err)
	}
	sources, analyses := store.NewDataSourceRepo(db), store.NewAnalysisRepo(db)
	staging := NewStaging(cfg, engine)
	box := auth.NewSecretBox(cfg, log)
	// Tests serve sources from loopback.
	importer := remote.NewImporter(engine, box, cfg, nil)
	imports := NewService(engine, workspace.NewTableLocks(), db.Tx(), store.NewImportDraftRepo(db), sources,
		analysis.NewCatalog(engine, sources, analyses, store.NewCubeRepo(db)), staging, importer,
		remote.NewConnections(importer, box, connections, sources), cfg, log)
	access := entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner}
	return env{ctx: ctx, engine: engine, access: access, imports: imports, sources: sources, conns: connections, staging: staging, cfg: cfg}
}

// rows runs a query in the workspace and returns its rows as TSV (NULL as \N).
func (e env) rows(t *testing.T, sqlText string) string {
	t.Helper()
	var lines []string
	err := e.engine.Session(e.ctx, e.access.WorkspaceID(), duck.Trusted, func(ctx context.Context, s *duck.Session) error {
		rows, err := s.Query(ctx, sqlText)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return err
			}
			cells := make([]string, len(cols))
			for i, v := range vals {
				cells[i] = v.String
				if !v.Valid {
					cells[i] = `\N`
				}
			}
			lines = append(lines, strings.Join(cells, "\t"))
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("%s: %v", sqlText, err)
	}
	return strings.Join(lines, "\n")
}

// exec runs a statement in the workspace.
func (e env) exec(t *testing.T, sqlText string) {
	t.Helper()
	err := e.engine.Session(e.ctx, e.access.WorkspaceID(), duck.Trusted, func(ctx context.Context, s *duck.Session) error {
		_, err := s.Exec(ctx, sqlText)
		return err
	})
	if err != nil {
		t.Fatalf("%s: %v", sqlText, err)
	}
}

// staged lists the workspace's staged files.
func (e env) staged(t *testing.T) []string {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(e.staging.Dir(e.access.WorkspaceID()), "*"))
	return left
}

func (e env) upload(t *testing.T, name string, body io.Reader) (Preview, error) {
	t.Helper()
	return e.imports.Upload(e.ctx, e.access, body, name, "")
}

func TestSemicolonCSVWithTitleLines(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "export.csv", strings.NewReader("Exported from ERP\nPeriod: Q1\nid;name;price\n1;apple;1,5\n2;pear;2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != "csv" || p.Options.Delimiter.String != ";" || p.Options.SkipRows.Int64 != 2 || len(p.Rows) != 2 {
		t.Fatalf("detected: %+v", p)
	}
	p, err = e.imports.Preview(e.ctx, e.access, p.DraftID, null.ValueFrom(Options{SkipRows: null.IntFrom(2)}))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range p.Columns {
		names = append(names, c.Name)
	}
	if p.Error.Valid || strings.Join(names, ",") != "id,name,price" || len(p.Rows) != 2 || p.Options.Delimiter.String != ";" {
		t.Fatalf("preview: %+v", p)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "erp_export"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 2 || r.Source.Kind != "upload" || r.Source.Origin.String != "export.csv" || r.Source.Definition.Valid {
		t.Fatalf("commit: %+v", r)
	}
	if got := e.rows(t, "SELECT price FROM erp_export WHERE id = 1"); got != "1,5" {
		t.Fatalf("price: %q", got)
	}
	// The draft is gone after commit, and the name is taken.
	if _, err := e.imports.Preview(e.ctx, e.access, p.DraftID, null.Value[Options]{}); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("draft after commit: %v", err)
	}
	if _, err := e.imports.Paste(e.ctx, e.access, "erp_export", "csv", "a\n1\n"); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("taken name: %v", err)
	}
}

func TestPreviewIsPartialOnlyWhenSampled(t *testing.T) {
	e := setup(t)
	small, err := e.upload(t, "small.csv", strings.NewReader("id,name\n1,a\n2,b\n3,c\n"))
	if err != nil {
		t.Fatal(err)
	}
	if small.Partial || len(small.Rows) != 3 {
		t.Fatalf("small file: partial %v, %d rows", small.Partial, len(small.Rows))
	}
	var big strings.Builder
	big.WriteString("id,text\n")
	for i := range 2000 {
		fmt.Fprintf(&big, "%d,%s\n", i, strings.Repeat("x", 200))
	}
	large, err := e.upload(t, "large.csv", strings.NewReader(big.String()))
	if err != nil {
		t.Fatal(err)
	}
	if !large.Partial {
		t.Fatalf("file larger than the sample: partial %v", large.Partial)
	}
}

func TestRetypedColumnsAndBadOptions(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "Sales 2024.csv", strings.NewReader("k,amount\na,1.5\nb,unknown\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.SuggestedTable != "sales_2024" {
		t.Fatal(p.SuggestedTable)
	}
	// Options that can't apply give a preview with an error, and the draft stays.
	bad, err := e.imports.Preview(e.ctx, e.access, p.DraftID, null.ValueFrom(Options{Delimiter: null.StringFrom(";;")}))
	if err != nil || !bad.Error.Valid {
		t.Fatalf("bad options: %+v %v", bad, err)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{
		Options: null.ValueFrom(Options{}),
		Columns: []tabular.Choice{{Key: "amount", Type: null.StringFrom("DOUBLE")}, {Key: "k", Name: null.StringFrom("key")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Source.TableName != "sales_2024" || len(r.Warnings) != 1 {
		t.Fatalf("%+v", r)
	}
	if got := e.rows(t, "SELECT key, amount FROM sales_2024 ORDER BY key"); got != "a\t1.5\nb\t\\N" {
		t.Fatalf("got %q", got)
	}
}

func TestRetypeWarningOnlyWhenATypeChanges(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "prices.csv", strings.NewReader("k,amount\na,1.5\nb,2\n"))
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]string{}
	for _, c := range p.Columns {
		types[c.Key] = c.Type
	}
	// The inferred type picked again, and a type on a column left out, change nothing.
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Columns: []tabular.Choice{
		{Key: "amount", Type: null.StringFrom(types["amount"])},
		{Key: "k", Type: null.StringFrom("BIGINT"), Include: null.BoolFrom(false)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Warnings) != 0 {
		t.Fatalf("warnings: %v", r.Warnings)
	}
}

func TestParquetUpload(t *testing.T) {
	e := setup(t)
	gen := filepath.Join(e.engine.FilesDir(e.access.WorkspaceID()), "gen.parquet")
	e.exec(t, "COPY (SELECT range AS id, range::VARCHAR AS label, DATE '2024-01-01' + range::INTEGER AS day FROM range(1000)) TO "+
		duck.String(gen)+" (FORMAT parquet)")
	body, err := os.Open(gen)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	p, err := e.upload(t, "events.parquet", body)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != "parquet" || len(p.Columns) != 3 || p.Columns[0].Name != "id" || p.Columns[2].Type != "DATE" || !p.Partial || len(p.Rows) != 50 {
		t.Fatalf("%+v", p)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "events_pq"})
	if err != nil || r.Rows != 1000 {
		t.Fatal(r, err)
	}
	if got := e.rows(t, "SELECT label, day::VARCHAR FROM events_pq WHERE id = 31"); got != "31\t2024-02-01" {
		t.Fatalf("got %q", got)
	}
}

func TestJSONLinesUpload(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "events.jsonl", strings.NewReader("{\"id\": 1, \"tags\": [\"a\"], \"at\": \"2024-01-02\"}\n{\"id\": 2, \"tags\": [], \"at\": null}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != "jsonl" || len(p.Rows) != 2 || p.Rows[0][1].String != `["a"]` {
		t.Fatalf("%+v", p)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Columns: []tabular.Choice{{Key: "id", Type: null.StringFrom("VARCHAR")}}})
	if err != nil || r.Rows != 2 || r.Source.TableName != "events" {
		t.Fatal(r, err)
	}
	if got := e.rows(t, "SELECT typeof(id), \"at\"::VARCHAR FROM events ORDER BY id"); got != "VARCHAR\t2024-01-02\nVARCHAR\t\\N" {
		t.Fatalf("got %q", got)
	}
}

// A row the inferred type can't hold fails the import (nothing is left behind), and reading that
// column as VARCHAR gets it in.
func TestBadRowFailsTheImport(t *testing.T) {
	e := setup(t)
	var body strings.Builder
	body.WriteString("id,v\n")
	for i := range 30000 {
		fmt.Fprintf(&body, "%d,x\n", i)
	}
	body.WriteString("oops,x\n")
	p, err := e.upload(t, "late.csv", strings.NewReader(body.String()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "late"})
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "set that column to VARCHAR") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("got %v", err)
	}
	if got := e.rows(t, "SELECT count(*) FROM duckdb_tables() WHERE table_name = 'late'"); got != "0" {
		t.Fatal("table of a failed import kept")
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "late", Columns: []tabular.Choice{{Key: "id", Type: null.StringFrom("VARCHAR")}}})
	if err != nil || r.Rows != 30001 {
		t.Fatal(r, err)
	}
}

// Staged files live in the workspace's own files directory, the only one its database can read.
func TestStagedFilesStayInTheWorkspace(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "x.csv", strings.NewReader("a\n1\n"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.imports.drafts.Get(e.ctx, e.access.WorkspaceID(), p.DraftID)
	if err != nil {
		t.Fatal(err)
	}
	files := e.engine.FilesDir(e.access.WorkspaceID()) + string(filepath.Separator)
	if !strings.HasPrefix(d.StagedPath.String, files+"staging"+string(filepath.Separator)) {
		t.Fatalf("staged at %s, outside %s", d.StagedPath.String, files)
	}
	// A draft pointing elsewhere (another workspace's staging) is refused.
	other := d
	other.WorkspaceID++
	if _, err := e.staging.Path(other); err == nil {
		t.Fatal("another workspace's draft path accepted")
	}
}

func TestURLImportAndRefresh(t *testing.T) {
	e := setup(t)
	body := "id;name\n1;a\n2;b\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
	t.Cleanup(srv.Close)
	r, err := e.imports.ImportRemote(e.ctx, e.access, remote.Spec{Kind: "url", URL: null.StringFrom(srv.URL + "/data/Shop%20Items.csv")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 2 || r.Source.Kind != "url" || r.Source.TableName != "shop_20items" || !r.Source.Definition.Valid ||
		r.Source.Origin.String != srv.URL+"/data/Shop%20Items.csv" {
		t.Fatalf("%+v", r)
	}
	if left := e.staged(t); len(left) != 0 {
		t.Fatalf("staged files kept: %v", left)
	}
	body = "id;name\n1;a\n2;b\n3;c\n"
	ds, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ds.RowCount.Int64 != 3 || e.rows(t, "SELECT name FROM shop_20items WHERE id = 3") != "c" {
		t.Fatalf("%+v", ds)
	}
	if got := e.rows(t, "SELECT count(*) FROM duckdb_tables() WHERE table_name LIKE '%"+workspace.TempSuffix+"'"); got != "0" {
		t.Fatal("temporary table kept")
	}
	if left := e.staged(t); len(left) != 0 {
		t.Fatalf("staged files kept: %v", left)
	}
}

func TestLegacyXlsIsRefused(t *testing.T) {
	e := setup(t)
	_, err := e.upload(t, "old.xls", strings.NewReader("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1\x00\x00\x00\x00"))
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), ".xls") {
		t.Fatalf("got %v", err)
	}
	if left := e.staged(t); len(left) != 0 {
		t.Fatalf("staged files kept: %v", left)
	}
}

func TestDraftsAreScopedToTheirWorkspace(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "x.csv", strings.NewReader("a\n1\n"))
	if err != nil {
		t.Fatal(err)
	}
	other := e.access
	other.Workspace.ID++
	if _, err := e.imports.Preview(e.ctx, other, p.DraftID, null.Value[Options]{}); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("other workspace: %v", err)
	}
	if err := e.imports.Discard(e.ctx, other, p.DraftID); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("other workspace: %v", err)
	}
	if err := e.imports.Discard(e.ctx, e.access, p.DraftID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.imports.Preview(e.ctx, e.access, p.DraftID, null.Value[Options]{}); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("discarded: %v", err)
	}
	if left := e.staged(t); len(left) != 0 {
		t.Fatalf("staged files kept: %v", left)
	}
}

func TestPasteAndRefreshRules(t *testing.T) {
	e := setup(t)
	r, err := e.imports.Paste(e.ctx, e.access, "pasted", "tsv", "a\tb\n1\tx\n2\ty")
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 2 || r.Source.Kind != "paste" || r.Source.Origin.Valid || r.Source.Format.String != "tsv" {
		t.Fatalf("%+v", r)
	}
	if _, err := e.imports.Paste(e.ctx, e.access, "p2", "parquet", "x"); err == nil || err.Error() != "Paste supports csv, tsv and jsonl" {
		t.Fatal(err)
	}
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID); err == nil || !strings.Contains(err.Error(), "upload the new file") {
		t.Fatal(err)
	}
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID+100); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatal(err)
	}
}

func TestExpireDrafts(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "x.csv", strings.NewReader("a\n1\n"))
	if err != nil {
		t.Fatal(err)
	}
	e.imports.staging.ttl = -1
	if _, err := e.imports.Preview(e.ctx, e.access, p.DraftID, null.Value[Options]{}); err != nil {
		t.Fatal(err)
	}
	n, err := e.imports.ExpireDrafts(e.ctx)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if left := e.staged(t); len(left) != 0 {
		t.Fatalf("staged files kept: %v", left)
	}
}

// Remote sources: unsafe URLs and private addresses are refused; no draft is left behind either way.
func TestRemoteGuards(t *testing.T) {
	e := setup(t)
	e.imports.remote = remote.NewImporter(e.engine, auth.NewSecretBox(e.cfg, slog.New(slog.DiscardHandler)), e.cfg,
		func(ip net.IP) bool { return !ip.IsLoopback() })
	for url, want := range map[string]string{
		"http://127.0.0.1:1/data.csv":                      "private address",
		"http://user:pass@objstore:8333/public/simple.csv": "credentials",
		"file:///etc/passwd":                               "Only http and https",
	} {
		_, err := e.imports.CreateRemote(e.ctx, e.access, remote.Spec{Kind: "url", URL: null.StringFrom(url)})
		if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", url, err, want)
		}
	}
	if _, err := e.imports.CreateRemote(e.ctx, e.access, remote.Spec{
		Kind: "s3", URL: null.StringFrom("s3://b/a.csv"),
		ConnectionID: null.IntFrom(12345),
	}); apperr.KindOf(err) != apperr.KindNotFound {
		t.Errorf("unknown connection: %v", err)
	}
	if n, err := e.imports.drafts.Expired(e.ctx, entities.Now().Add(time.Hour*24*365)); err != nil || len(n) != 0 {
		t.Fatalf("drafts left: %v %v", n, err)
	}
	if left := e.staged(t); len(left) != 0 {
		t.Fatalf("staged files kept: %v", left)
	}
}
