package ingest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/ingest/tabular"
)

// Connections keep their secret sealed in the metadata database, never hand it out, and can't be
// deleted while a source uses them.
func TestConnections(t *testing.T) {
	e := setup(t)
	conns := e.imports.connections
	const plain = "s3cret-value"
	c, err := conns.Create(e.ctx, e.access, remote.NewConnection{
		Name: "Lake", Kind: "s3", Endpoint: null.StringFrom("http://127.0.0.1:8333"),
		AccessKeyID: null.StringFrom("key"), SecretAccessKey: null.StringFrom(plain),
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "lake" || c.Secret != "" {
		t.Fatalf("%+v", c)
	}
	stored, err := e.conns.Get(e.ctx, e.access.WorkspaceID(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Secret == "" || strings.Contains(stored.Secret, plain) {
		t.Fatalf("stored secret %q", stored.Secret)
	}
	for k, v := range stored.Params {
		if strings.Contains(strings.ToLower(k), "secret") || v == plain {
			t.Fatalf("secret in params: %v", stored.Params)
		}
	}
	if got, err := conns.Get(e.ctx, e.access, c.ID); err != nil || got.Secret != "" {
		t.Fatalf("Get: %+v %v", got, err)
	}
	if _, err := conns.Create(e.ctx, e.access, remote.NewConnection{
		Name: "lake", Kind: "s3", AccessKeyID: null.StringFrom("k"),
		SecretAccessKey: null.StringFrom("s"),
	}); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := conns.Tables(e.ctx, e.access, c.ID); err == nil || err.Error() != "Only database connections have tables" {
		t.Fatal(err)
	}
	src, err := e.sources.Create(e.ctx, entities.DataSource{
		WorkspaceID: e.access.WorkspaceID(), TableName: "events", Kind: "s3",
		ConnectionID: null.IntFrom(c.ID), CreatedAt: entities.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := conns.Delete(e.ctx, e.access, c.ID); apperr.KindOf(err) != apperr.KindConflict || !strings.Contains(err.Error(), "used by 1 imported source;") {
		t.Fatalf("in use: %v", err)
	}
	if err := e.sources.Delete(e.ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := conns.Delete(e.ctx, e.access, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Get(e.ctx, e.access, c.ID); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatal(err)
	}
}

// A database connection is tested before it is recorded; when that fails nothing is kept. Needs the
// bundled postgres extension (`make extensions`).
func TestUnreachableDatabaseConnection(t *testing.T) {
	e := setup(t)
	_, err := e.imports.connections.Create(e.ctx, e.access, remote.NewConnection{
		Name: "nowhere", Kind: "postgresql", Host: null.StringFrom("127.0.0.1"),
		Port: null.IntFrom(1), Database: null.StringFrom("d"), User: null.StringFrom("u"), Password: null.StringFrom("p4ssword"),
	})
	if apperr.KindOf(err) == apperr.KindUnavailable {
		t.Skip(err)
	}
	if apperr.KindOf(err) != apperr.KindInvalid || strings.Contains(err.Error(), "p4ssword") {
		t.Fatalf("unreachable database: %v", err)
	}
	if l, _ := e.imports.connections.List(e.ctx, e.access); len(l) != 0 {
		t.Fatal("failed connection kept")
	}
}

// An S3 snapshot is exported by a fetcher, loaded into the workspace and refreshed the same way.
// Needs the bundled httpfs extension.
func TestS3ImportAndRefresh(t *testing.T) {
	e := setup(t)
	body := "id,amount\n1,1.5\n2,oops\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lake/sales.csv" {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "sales.csv", time.Time{}, strings.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	c, err := e.imports.connections.Create(e.ctx, e.access, remote.NewConnection{
		Name: "lake", Kind: "s3", Endpoint: null.StringFrom(srv.URL), AccessKeyID: null.StringFrom("key"),
		SecretAccessKey: null.StringFrom("s3cret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	spec := remote.Spec{Kind: "s3", URL: null.StringFrom("s3://lake/sales.csv"), ConnectionID: null.IntFrom(c.ID)}
	p, err := e.imports.CreateRemote(e.ctx, e.access, spec)
	if apperr.KindOf(err) == apperr.KindUnavailable {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "s3" || p.Format != "csv" || len(p.Rows) != 2 || p.SuggestedTable != "sales" {
		t.Fatalf("%+v", p)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Columns: []tabular.Choice{{Key: "amount", Type: null.StringFrom("DOUBLE")}}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 2 || len(r.Warnings) != 1 || r.Source.ConnectionID.Int64 != c.ID || strings.Contains(r.Source.Definition.String, "s3cret") {
		t.Fatalf("%+v", r)
	}
	if got := e.rows(t, "SELECT id, amount FROM sales ORDER BY id"); got != "1\t1.5\n2\t\\N" {
		t.Fatalf("got %q", got)
	}
	body += "3,4.5\n"
	ds, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID)
	if err != nil || ds.RowCount.Int64 != 3 {
		t.Fatal(ds, err)
	}

	// A schema is replayed too: a value that doesn't fit fails the refresh.
	body = "id,amount\n1,1.5\n2,2.5\n"
	p, err = e.imports.CreateRemote(e.ctx, e.access, spec)
	if err != nil {
		t.Fatal(err)
	}
	r, err = e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "typed_sales", Options: null.ValueFrom(Options{Schema: null.StringFrom("id string, amount decimal(6,2)")})})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.rows(t, "SELECT typeof(id), typeof(amount) FROM typed_sales LIMIT 1"); got != "VARCHAR\tDECIMAL(6,2)" {
		t.Fatalf("got %q", got)
	}
	body += "3,oops\n"
	if _, err := e.imports.RefreshSource(e.ctx, e.access, r.Source.ID); err == nil || !strings.Contains(err.Error(), "Column 'amount': the value 'oops'") {
		t.Fatalf("got %v", err)
	}
	if left := e.staged(t); len(left) != 0 {
		t.Fatalf("staged files kept: %v", left)
	}
}

func TestS3ReplacesAnImport(t *testing.T) {
	e := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "sales.csv", time.Time{}, strings.NewReader("id,amount\n1,1.5\n2,2.5\n3,3.5\n"))
	}))
	t.Cleanup(srv.Close)
	if _, err := e.imports.Paste(e.ctx, e.access, PasteRequest{Table: "sales", Data: "id,amount\n1,9\n"}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "CREATE VIEW sales_total AS SELECT sum(amount) AS total FROM sales")
	c, err := e.imports.connections.Create(e.ctx, e.access, remote.NewConnection{
		Name: "lake", Kind: "s3", Endpoint: null.StringFrom(srv.URL), AccessKeyID: null.StringFrom("key"),
		SecretAccessKey: null.StringFrom("s3cret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.imports.CreateRemote(e.ctx, e.access, remote.Spec{Kind: "s3", URL: null.StringFrom("s3://lake/sales.csv"), ConnectionID: null.IntFrom(c.ID)})
	if apperr.KindOf(err) == apperr.KindUnavailable {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.imports.Commit(e.ctx, e.access, p.DraftID, CommitRequest{Table: "sales", Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 3 || r.Source.Kind != "s3" || !r.Source.Definition.Valid || r.Source.ConnectionID.Int64 != c.ID {
		t.Fatalf("%+v", r)
	}
	if got := e.rows(t, "SELECT total FROM sales_total"); got != "7.5" {
		t.Errorf("view reads %q", got)
	}
}
