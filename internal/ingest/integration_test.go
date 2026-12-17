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
	ctx      context.Context
	engine   *duck.Engine
	access   entities.WorkspaceAccess
	imports  *Service
	sources  *store.DataSourceRepo
	analyses *store.AnalysisRepo
	conns    *store.ConnectionRepo
	staging  *Staging
	refs     *store.ReferenceRepo
	cfg      *config.Config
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
	refs := store.NewReferenceRepo(db)
	imports := NewService(engine, workspace.NewTableLocks(), db.Tx(), store.NewImportDraftRepo(db), sources,
		analysis.NewCatalog(engine, sources, analyses, store.NewCubeRepo(db), store.NewTableNoteRepo(db), refs), staging, importer,
		remote.NewConnections(importer, box, connections, sources), cfg, log)
	access := entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner}
	return env{
		ctx: ctx, engine: engine, access: access, imports: imports, sources: sources, analyses: analyses,
		conns: connections, staging: staging, refs: refs, cfg: cfg,
	}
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
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "erp_export", Format: "csv", Data: "a\n1\n"}); apperr.KindOf(err) != apperr.KindConflict {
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
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "set that column's type in the schema") || strings.Contains(err.Error(), "\n") {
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

func TestReferenceTablesAreNotRebuilt(t *testing.T) {
	e := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "id,name\n1,a\n") }))
	t.Cleanup(srv.Close)
	r, err := e.imports.ImportRemote(e.ctx, e.access, remote.Spec{Kind: "url", URL: null.StringFrom(srv.URL + "/codes.csv")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.refs.Create(e.ctx, entities.ReferenceTable{WorkspaceID: e.access.WorkspaceID(), Table: "codes", CreatedAt: entities.Now()}); err != nil {
		t.Fatal(err)
	}
	// Refreshing or replacing would drop the edits: both are refused until it stops being editable.
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "codes", Data: "id\n9\n", Replace: true}); apperr.KindOf(err) != apperr.KindConflict ||
		!strings.Contains(err.Error(), "edits") {
		t.Fatalf("replace: %v", err)
	}
	if e.rows(t, "SELECT name FROM codes") != "a" {
		t.Fatal("rows changed")
	}
	if err := e.refs.Delete(e.ctx, e.access.WorkspaceID(), "CODES"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID); err != nil {
		t.Fatal(err)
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
	r, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "pasted", Format: "tsv", Data: "a\tb\n1\tx\n2\ty"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 2 || r.Source.Kind != "paste" || r.Source.Origin.Valid || r.Source.Format.String != "tsv" {
		t.Fatalf("%+v", r)
	}
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "p2", Format: "parquet", Data: "x"}); err == nil || err.Error() != "Paste supports csv, tsv and jsonl" {
		t.Fatal(err)
	}
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID); err == nil || !strings.Contains(err.Error(), "upload the new file") {
		t.Fatal(err)
	}
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID+100); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatal(err)
	}
}

func TestReplaceKeepsTheNameAndItsViews(t *testing.T) {
	e := setup(t)
	first, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "cities", Data: "city,pop\nBerlin,3\n"})
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "CREATE VIEW big AS SELECT city FROM cities WHERE pop > 2")
	if _, err := e.analyses.Create(e.ctx, entities.Analysis{
		WorkspaceID: e.access.WorkspaceID(), Name: "city_copy", SQL: "SELECT * FROM cities",
		Materialization: entities.MaterializeTable, DependsOn: []string{"cities"}, CreatedAt: entities.Now(), UpdatedAt: entities.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	p, err := e.upload(t, "cities.csv", strings.NewReader("city,pop\nParis,2\nRome,4\nOslo,5\n"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "cities", Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 3 || r.Source.ID != first.Source.ID || r.Source.Kind != "upload" || r.Source.Origin.String != "cities.csv" {
		t.Errorf("result %+v", r)
	}
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "city_copy") {
		t.Errorf("warnings %q", r.Warnings)
	}
	if got := e.rows(t, "SELECT city FROM big ORDER BY city"); got != "Oslo\nRome" {
		t.Errorf("view reads %q", got)
	}
	if got := e.rows(t, "SELECT count(*) FROM duckdb_tables() WHERE table_name LIKE '%__refresh'"); got != "0" {
		t.Errorf("temporary tables left: %s", got)
	}
	ds, err := e.sources.ByTable(e.ctx, e.access.WorkspaceID(), "cities")
	if err != nil || ds.RowCount.Int64 != 3 || ds.Kind != "upload" {
		t.Errorf("source %+v %v", ds, err)
	}
	if left := e.staged(t); len(left) != 0 {
		t.Errorf("staged files left: %v", left)
	}
}

func TestReplaceRefusals(t *testing.T) {
	e := setup(t)
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "nope", Data: "a\n1\n", Replace: true}); apperr.KindOf(err) != apperr.KindNotFound {
		t.Errorf("nothing to replace: %v", err)
	}
	e.exec(t, "CREATE TABLE handmade AS SELECT 1 AS a")
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "handmade", Data: "a\n2\n", Replace: true}); apperr.KindOf(err) != apperr.KindConflict ||
		!strings.Contains(err.Error(), "isn't an imported table") {
		t.Errorf("not an import: %v", err)
	}
	if got := e.rows(t, "SELECT a FROM handmade"); got != "1" {
		t.Errorf("handmade changed: %q", got)
	}
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "kept", Data: "a\n1\n"}); err != nil {
		t.Fatal(err)
	}
	// A failed replace leaves the old rows.
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{
		Table: "kept", Data: "a\nx\n", Replace: true,
		Columns: []tabular.Choice{{Key: "a", Type: null.StringFrom("integer")}},
	}); err == nil {
		t.Fatal("a bad value should fail the replace")
	}
	if got := e.rows(t, "SELECT a FROM kept"); got != "1" {
		t.Errorf("kept reads %q", got)
	}
	// So does a file that can't be read at all.
	p, err := e.upload(t, "kept.xlsx", strings.NewReader("PK\x03\x04 not really a workbook"))
	if err == nil {
		if _, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "kept", Replace: true}); err == nil {
			t.Fatal("a broken workbook should fail the replace")
		}
	}
	if got := e.rows(t, "SELECT a FROM kept"); got != "1" {
		t.Errorf("kept reads %q", got)
	}
	if got := e.rows(t, "SELECT count(*) FROM duckdb_tables() WHERE table_name LIKE '%"+workspace.TempSuffix+"'"); got != "0" {
		t.Errorf("temporary tables left: %s", got)
	}
	if _, err := e.analyses.Create(e.ctx, entities.Analysis{
		WorkspaceID: e.access.WorkspaceID(), Name: "summary", SQL: "SELECT 1", Materialization: entities.MaterializeView,
		CreatedAt: entities.Now(), UpdatedAt: entities.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "summary", Data: "a\n2\n", Replace: true}); apperr.KindOf(err) != apperr.KindConflict {
		t.Errorf("an analysis: %v", err)
	}
	// Names match the import case-insensitively, as DuckDB does.
	r, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "KEPT", Data: "a\n7\n8\n", Replace: true})
	if err != nil || r.Source.TableName != "kept" || r.Rows != 2 {
		t.Errorf("case-insensitive replace: %+v %v", r, err)
	}
}

func TestReplaceAURLImportWithAFile(t *testing.T) {
	e := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "id\n1\n") }))
	t.Cleanup(srv.Close)
	r, err := e.imports.ImportRemote(e.ctx, e.access, remote.Spec{Kind: "url", URL: null.StringFrom(srv.URL + "/items.csv")}, "")
	if err != nil {
		t.Fatal(err)
	}
	ds := r.Source
	ds.Schedule.EveryMinutes = null.IntFrom(60)
	if err := e.sources.Update(e.ctx, ds); err != nil {
		t.Fatal(err)
	}
	// The same source again keeps the schedule.
	same, err := e.imports.CreateRemote(e.ctx, e.access, remote.Spec{Kind: "url", URL: null.StringFrom(srv.URL + "/items.csv")})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := e.imports.Commit(e.ctx, e.access, same.DraftID, CommitRequest{Table: "items", Replace: true}); err != nil || len(r.Warnings) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if got, _ := e.sources.Get(e.ctx, e.access.WorkspaceID(), r.Source.ID); got.Schedule.EveryMinutes.Int64 != 60 {
		t.Errorf("schedule lost: %+v", got.Schedule)
	}
	p, err := e.upload(t, "items.csv", strings.NewReader("id\n1\n2\n"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "items", Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 1 || rep.Warnings[0] != unscheduledWarning {
		t.Errorf("warnings %q", rep.Warnings)
	}
	got, err := e.sources.Get(e.ctx, e.access.WorkspaceID(), r.Source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "upload" || got.Definition.Valid || got.Schedule.EveryMinutes.Valid || got.RowCount.Int64 != 2 {
		t.Errorf("source %+v", got)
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

// Uploaded text with a schema: declared types are kept for the commit, misfits fail it, and pasted text
// takes the same options.
func TestTextSchema(t *testing.T) {
	e := setup(t)
	p, err := e.upload(t, "people.csv", strings.NewReader("id,age,joined\n1,30,2024-01-02\n2,n/a,2024-02-03\n"))
	if err != nil {
		t.Fatal(err)
	}
	p, err = e.imports.Preview(e.ctx, e.access, p.DraftID, null.ValueFrom(Options{Schema: null.StringFrom("id string, joined timestamp")}))
	if err != nil || p.Error.Valid {
		t.Fatalf("%+v %v", p, err)
	}
	if c := p.Columns[0]; c.Type != "VARCHAR" || c.Detected != "BIGINT" {
		t.Fatalf("%+v", p.Columns)
	}
	if _, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "people"}); err != nil {
		t.Fatal(err)
	}
	if got := e.rows(t, "SELECT typeof(id), typeof(age), typeof(joined) FROM people LIMIT 1"); got != "VARCHAR\tVARCHAR\tTIMESTAMP" {
		t.Fatalf("got %q", got)
	}

	_, err = e.imports.Paste(e.ctx, e.access, PasteRequest{
		Table: "pasted_people", Data: "id,age\n1,30\n2,n/a\n", Options: null.ValueFrom(Options{Schema: null.StringFrom("age int")}),
	})
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "Column 'age': the value 'n/a' isn't a valid BIGINT") {
		t.Fatalf("got %v", err)
	}
	r, err := e.imports.Paste(e.ctx, e.access, PasteRequest{
		Table: "pasted_people", Data: "id,age\n1,30\n2,n/a\n", Options: null.ValueFrom(Options{Schema: null.StringFrom("bad blob")}),
	})
	if err == nil {
		t.Fatalf("an unparsable schema should fail: %+v", r)
	}
	r, err = e.imports.Paste(e.ctx, e.access, PasteRequest{
		Table: "pasted_people", Data: "id,age\n1,30\n2,n/a\n", Columns: []tabular.Choice{{Key: "age", Include: null.BoolFrom(false)}},
	})
	if err != nil || r.Rows != 2 {
		t.Fatal(r, err)
	}
	if got := e.rows(t, "SELECT string_agg(column_name, ',') FROM duckdb_columns() WHERE table_name = 'pasted_people'"); got != "id" {
		t.Fatalf("got %q", got)
	}
}

// A URL snapshot keeps its schema, type detection and excluded columns: a refresh reads it the same way,
// and fails when new data doesn't fit a declared type.
func TestURLSchemaRefresh(t *testing.T) {
	e := setup(t)
	body := `{"id": 1, "day": "2024-01-02", "tags": [1, 2], "meta": {"k": 1}}` + "\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
	t.Cleanup(srv.Close)
	p, err := e.imports.CreateRemote(e.ctx, e.access, remote.Spec{Kind: "url", URL: null.StringFrom(srv.URL + "/events.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Schema: null.StringFrom("day date, id string, tags auto"), TypeDetection: null.StringFrom("full")}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{
		Table: "events", Options: null.ValueFrom(opts), Columns: []tabular.Choice{{Key: "meta", Include: null.BoolFrom(false)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	types := "SELECT string_agg(column_name || ' ' || data_type, ', ' ORDER BY column_index) FROM duckdb_columns() WHERE table_name = 'events'"
	if got := e.rows(t, types); got != "id VARCHAR, day DATE, tags BIGINT[]" {
		t.Fatalf("got %q", got)
	}
	// The excluded column changes shape, which doesn't matter; a later row still fits.
	body += `{"id": 2, "day": "2024-01-03", "tags": [], "meta": "flat now"}` + "\n"
	ds, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID)
	if err != nil || ds.RowCount.Int64 != 2 || e.rows(t, types) != "id VARCHAR, day DATE, tags BIGINT[]" {
		t.Fatal(ds, err, e.rows(t, types))
	}
	body += `{"id": 3, "day": "soon", "tags": []}` + "\n"
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID); err == nil || !strings.Contains(err.Error(), "Column 'day': the value 'soon' isn't a valid DATE") {
		t.Fatalf("got %v", err)
	}
	if got := e.rows(t, "SELECT count(*) FROM events"); got != "2" {
		t.Fatalf("a failed refresh changed the table: %s rows", got)
	}
}
