package remote

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/tabular"
)

// importer is an Importer on a fresh engine, with the built-in extensions (`make extensions`), or those in
// WORKBENCH_TEST_EXTENSION_DIR; tests that need one skip without it.
func importer(t *testing.T, rule AddressRule) (*Importer, *duck.Engine) {
	t.Helper()
	cfg := &config.Config{DataDir: t.TempDir(), DuckDB: config.DuckDB{
		MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60,
		ExtensionDir: os.Getenv("WORKBENCH_TEST_EXTENSION_DIR"),
	}}
	e := duck.New(cfg, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = e.Shutdown(context.Background()) })
	return NewImporter(e, box(t), cfg, rule), e
}

func skipUnavailable(t *testing.T, err error) {
	t.Helper()
	if apperr.KindOf(err) == apperr.KindUnavailable {
		t.Skipf("bundled extension missing (run make extensions): %v", err)
	}
}

func onlyV4Loopback(ip net.IP) bool { return ip.Equal(net.IPv4(127, 0, 0, 1)) }

func refusesLoopback(ip net.IP) bool { return !ip.IsLoopback() && !ip.IsPrivate() }

func TestDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.csv":
			_, _ = io.WriteString(w, "a,b\n1,2\n")
		case "/hop":
			http.Redirect(w, r, "/a.csv", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/big":
			_, _ = w.Write(make([]byte, 2048))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	im, _ := importer(t, onlyV4Loopback)
	dir := t.TempDir()
	path := func(n string) string { return filepath.Join(dir, n) }

	n, err := im.Download(context.Background(), srv.URL+"/hop", path("ok"), 1024)
	if err != nil || n != 8 {
		t.Fatal(n, err)
	}
	if b, _ := os.ReadFile(path("ok")); string(b) != "a,b\n1,2\n" {
		t.Fatalf("%q", b)
	}
	for name, tc := range map[string]struct {
		url  string
		kind apperr.Kind
		msg  string
	}{
		"too large": {srv.URL + "/big", apperr.KindTooLarge, "larger than"},
		"not found": {srv.URL + "/nope", apperr.KindInvalid, "404"},
		"redirects": {srv.URL + "/loop", apperr.KindInvalid, "redirects more than"},
		"scheme":    {"file:///etc/passwd", apperr.KindInvalid, "Only http and https"},
	} {
		_, err := im.Download(context.Background(), tc.url, path(name), 1024)
		if apperr.KindOf(err) != tc.kind || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: got %v", name, err)
		}
		if _, statErr := os.Stat(path(name)); statErr == nil {
			t.Errorf("%s: file kept", name)
		}
	}
}

// Private destinations are refused as they are dialed: directly, and through a redirect from an allowed
// host.
func TestDownloadRefusesPrivateAddresses(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "x\n") }))
	t.Cleanup(ok.Close)

	strict, _ := importer(t, refusesLoopback)
	_, err := strict.Download(context.Background(), ok.URL+"/a.csv", filepath.Join(t.TempDir(), "f"), 1024)
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("loopback: %v", err)
	}
	_, err = strict.Download(context.Background(), "http://localhost:"+ok.URL[strings.LastIndex(ok.URL, ":")+1:]+"/a.csv", filepath.Join(t.TempDir(), "f"), 1024)
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("localhost: %v", err)
	}

	// Redirect from the allowed 127.0.0.1 to the refused ::1.
	l6, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback")
	}
	internal := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "secret\n") }))
	internal.Listener = l6
	internal.Start()
	t.Cleanup(internal.Close)
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL+"/x.csv", http.StatusFound)
	}))
	t.Cleanup(hop.Close)
	im, _ := importer(t, onlyV4Loopback)
	_, err = im.Download(context.Background(), hop.URL+"/a.csv", filepath.Join(t.TempDir(), "f"), 1024)
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("redirect to ::1: %v", err)
	}
	// Allowed when the rule allows it.
	all, _ := importer(t, nil)
	if _, err := all.Download(context.Background(), hop.URL+"/a.csv", filepath.Join(t.TempDir(), "f"), 1024); err != nil {
		t.Fatal(err)
	}
}

// s3Server serves files path-style (/bucket/key) with HEAD and ranges, like S3 for httpfs.
func s3Server(t *testing.T, files map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=key/") {
			http.Error(w, "unsigned", http.StatusForbidden)
			return
		}
		http.ServeContent(w, r, r.URL.Path, time.Time{}, strings.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestS3PreviewAndExport(t *testing.T) {
	srv := s3Server(t, map[string]string{"/lake/sales.csv": "Report\nid;amount\n1;1.5\n2;oops\n"})
	im, e := importer(t, nil)
	sealed, err := im.box.Seal("s3cret", secretContext(1, "lake"))
	if err != nil {
		t.Fatal(err)
	}
	conn := null.ValueFrom(entities.Connection{
		WorkspaceID: 1, Name: "lake", Kind: "s3", Secret: sealed,
		Params: map[string]any{"endpoint": srv.URL, "accessKeyId": "key", "region": "us-east-1"},
	})
	spec := Spec{Kind: "s3", URL: null.StringFrom("s3://lake/sales.csv"), ConnectionID: null.IntFrom(1)}
	in, err := im.Preview(context.Background(), spec, conn, tabular.Text{})
	skipUnavailable(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if in.Format != "csv" || in.Text.Delimiter.String != ";" || in.Text.SkipRows.Int64 != 1 || len(in.Rows) != 2 ||
		!reflect.DeepEqual(in.Columns, []tabular.Column{{Name: "id", Type: "BIGINT"}, {Name: "amount", Type: "VARCHAR"}}) {
		t.Fatalf("%+v", in)
	}
	file := filepath.Join(e.FilesDir(1), "x.parquet")
	if err := os.MkdirAll(e.FilesDir(1), 0o700); err != nil {
		t.Fatal(err)
	}
	ex, err := im.Export(context.Background(), spec, conn, in.Text, []tabular.Choice{{Key: "amount", Type: null.StringFrom("DOUBLE")}}, file)
	if err != nil || ex.Retyped != 1 {
		t.Fatal(ex, err)
	}
	var n, nulls int64
	err = e.Session(context.Background(), 1, duck.Trusted, func(ctx context.Context, s *duck.Session) error {
		return s.QueryRow(ctx, "SELECT count(*), count(*) FILTER (amount IS NULL) FROM read_parquet("+duck.String(file)+")", nil, &n, &nulls)
	})
	if err != nil || n != 2 || nulls != 1 {
		t.Fatal(n, nulls, err)
	}
	// A wrong key is refused by the server, and the secret doesn't show in the error.
	bad := conn.V
	bad.Params = map[string]any{"endpoint": srv.URL, "accessKeyId": "other"}
	_, err = im.Preview(context.Background(), spec, null.ValueFrom(bad), tabular.Text{})
	if apperr.KindOf(err) != apperr.KindInvalid || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("wrong key: %v", err)
	}
	// The endpoint is checked again before each use.
	strict, _ := importer(t, refusesLoopback)
	strict.box = im.box
	if _, err := strict.Preview(context.Background(), spec, conn, tabular.Text{}); apperr.KindOf(err) != apperr.KindInvalid ||
		!strings.Contains(err.Error(), "private address") {
		t.Fatalf("private endpoint: %v", err)
	}
}

// Connection strings can't be bent by their values, and a failed connection's error doesn't carry the
// password (DuckDB repeats the whole connection string).
func TestDatabaseConnectFailureHidesPassword(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := int64(l.Addr().(*net.TCPAddr).Port)
	_ = l.Close() // a closed port: connection refused
	for _, kind := range []string{"postgresql", "mysql"} {
		t.Run(kind, func(t *testing.T) {
			im, _ := importer(t, nil)
			const password = `pa'ss"w\ord-UNIQUE`
			c := entities.Connection{
				WorkspaceID: 1, Name: "db", Kind: kind,
				Params: map[string]any{"host": "127.0.0.1", "port": port, "database": `d' host='evil`, "user": `u" host="evil`},
			}
			var err error
			if c.Secret, err = im.box.Seal(password, secretContext(1, "db")); err != nil {
				t.Fatal(err)
			}
			_, err = im.attach(context.Background(), c)
			skipUnavailable(t, err)
			if apperr.KindOf(err) != apperr.KindInvalid {
				t.Fatalf("got %v", err)
			}
			msg := err.Error()
			if strings.Contains(msg, "UNIQUE") || strings.Contains(msg, "evil") {
				t.Fatalf("leaks: %s", msg)
			}
			t.Log(msg)
			if !strings.Contains(msg, "127.0.0.1") {
				t.Fatalf("not the configured host: %s", msg)
			}
		})
	}
}

// Behind an address rule, httpfs reaches S3 only through the checking proxy: a destination allowed when
// the endpoint was checked but refused by the time it is dialed (DNS rebinding) fails.
func TestS3RequestsAreCheckedWhenDialed(t *testing.T) {
	srv := s3Server(t, map[string]string{"/lake/a.csv": "x\n1\n"})
	var checks atomic.Int32
	rule := func(ip net.IP) bool { checks.Add(1); return onlyV4Loopback(ip) }
	im, _ := importer(t, rule)
	sealed, _ := im.box.Seal("s3cret", secretContext(1, "lake"))
	conn := null.ValueFrom(entities.Connection{
		WorkspaceID: 1, Name: "lake", Kind: "s3", Secret: sealed,
		Params: map[string]any{"endpoint": srv.URL, "accessKeyId": "key"},
	})
	spec := Spec{Kind: "s3", URL: null.StringFrom("s3://lake/a.csv")}
	in, err := im.Preview(context.Background(), spec, conn, tabular.Text{})
	skipUnavailable(t, err)
	if err != nil || len(in.Rows) != 1 {
		t.Fatal(in, err)
	}
	if checks.Load() < 2 {
		t.Fatalf("only %d address checks: requests didn't go through the proxy", checks.Load())
	}
	// Allowed at the endpoint check, refused when dialed.
	var first atomic.Bool
	im.rule = func(net.IP) bool { return first.CompareAndSwap(false, true) }
	_, err = im.Preview(context.Background(), spec, conn, tabular.Text{})
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "imports.allow_private_hosts") {
		t.Fatalf("rebound: %v", err)
	}
}

// The proxy tunnels https (CONNECT) and forwards http to allowed addresses only.
func TestProxy(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "tls") }))
	t.Cleanup(tlsSrv.Close)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "plain") }))
	t.Cleanup(plain.Close)
	get := func(rule AddressRule, target string) (string, int, error) {
		p, err := startProxy(rule)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		tr := tlsSrv.Client().Transport.(*http.Transport).Clone()
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: p.Addr()})
		resp, err := (&http.Client{Transport: tr}).Get(target)
		if err != nil {
			return "", 0, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b), resp.StatusCode, nil
	}
	for _, target := range []string{tlsSrv.URL, plain.URL} {
		if body, code, err := get(onlyV4Loopback, target); err != nil || code != 200 || body == "" {
			t.Errorf("%s allowed: %q %d %v", target, body, code, err)
		}
		if _, code, err := get(refusesLoopback, target); err == nil && code != http.StatusForbidden {
			t.Errorf("%s refused: %d", target, code)
		}
	}
}

func TestDatabaseHostsFollowTheRule(t *testing.T) {
	im, _ := importer(t, refusesLoopback)
	sealed, _ := im.box.Seal("pw", secretContext(1, "db"))
	for _, host := range []string{"127.0.0.1", "localhost"} {
		_, err := im.attach(context.Background(), entities.Connection{
			WorkspaceID: 1, Name: "db", Kind: "postgresql", Secret: sealed,
			Params: map[string]any{"host": host, "port": int64(5432), "database": "d", "user": "u"},
		})
		if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "imports.allow_private_hosts") {
			t.Errorf("%s: %v", host, err)
		}
	}
}
