package remote

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
)

// fakeConnections is a ConnectionRepo in memory.
type fakeConnections struct {
	rows []entities.Connection
}

func (f *fakeConnections) Get(_ context.Context, ws, id int64) (entities.Connection, error) {
	for _, c := range f.rows {
		if c.WorkspaceID == ws && c.ID == id {
			return c, nil
		}
	}
	return entities.Connection{}, entities.ErrNotFound
}

func (f *fakeConnections) ByName(_ context.Context, ws int64, name string) (entities.Connection, error) {
	for _, c := range f.rows {
		if c.WorkspaceID == ws && c.Name == name {
			return c, nil
		}
	}
	return entities.Connection{}, entities.ErrNotFound
}

func (f *fakeConnections) List(_ context.Context, ws int64) ([]entities.Connection, error) {
	var out []entities.Connection
	for _, c := range f.rows {
		if c.WorkspaceID == ws {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeConnections) Create(_ context.Context, c entities.Connection) (int64, error) {
	c.ID = int64(len(f.rows) + 1)
	f.rows = append(f.rows, c)
	return c.ID, nil
}

func (f *fakeConnections) Delete(_ context.Context, id int64) error {
	for i, c := range f.rows {
		if c.ID == id {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
		}
	}
	return nil
}

// fakeSources is the part of DataSourceRepo connections use.
type fakeSources struct {
	domain.DataSourceRepo
	using int64
}

func (f fakeSources) CountUsingConnection(context.Context, int64) (int64, error) { return f.using, nil }

func box(t *testing.T) *auth.SecretBox {
	t.Helper()
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	return auth.NewSecretBox(&config.Config{SecretKey: key, DataDir: t.TempDir()}, slog.New(slog.DiscardHandler))
}

func TestParamsFor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		req    NewConnection
		params map[string]any
		secret string
	}{
		{
			name: "postgresql",
			req: NewConnection{
				Kind: "postgresql", Host: null.StringFrom(" db "), Database: null.StringFrom("shop"),
				User: null.StringFrom("u"), Password: null.StringFrom("secret"),
			},
			params: map[string]any{"host": "db", "port": int64(5432), "database": "shop", "user": "u", "schema": "public"},
			secret: "secret",
		},
		{
			name: "mysql",
			req: NewConnection{
				Kind: "mysql", Host: null.StringFrom("db"), Port: null.IntFrom(3307), Database: null.StringFrom("shop"),
				User: null.StringFrom("u"), Password: null.StringFrom("secret"),
			},
			params: map[string]any{"host": "db", "port": int64(3307), "database": "shop", "user": "u"},
			secret: "secret",
		},
		{
			name: "s3",
			req: NewConnection{
				Kind: "s3", Endpoint: null.StringFrom("https://minio:9000/"), Region: null.StringFrom("eu-west-1"),
				AccessKeyID: null.StringFrom("k"), SecretAccessKey: null.StringFrom("secret"),
			},
			params: map[string]any{"endpoint": "https://minio:9000/", "region": "eu-west-1", "accessKeyId": "k"},
			secret: "secret",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params, secret, err := paramsFor(tc.req.Kind, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(params, tc.params) || secret != tc.secret {
				t.Errorf("params = %v, secret %q", params, secret)
			}
		})
	}
}

func TestCreateConnectionValidates(t *testing.T) {
	s := NewConnections(nil, box(t), &fakeConnections{}, fakeSources{})
	access := entities.WorkspaceAccess{Workspace: entities.Workspace{ID: 1}}
	pg := func(mod func(*NewConnection)) NewConnection {
		c := NewConnection{
			Name: "shop", Kind: "postgresql", Host: null.StringFrom("db"), Database: null.StringFrom("shop"),
			User: null.StringFrom("u"), Password: null.StringFrom("p"),
		}
		mod(&c)
		return c
	}
	for _, tc := range []struct {
		name string
		req  NewConnection
		err  string
	}{
		{"no name", pg(func(c *NewConnection) { c.Name = " " }), "name is required"},
		{"bad name", pg(func(c *NewConnection) { c.Name = "my shop" }), "Invalid name"},
		{"bad kind", pg(func(c *NewConnection) { c.Kind = "oracle" }), "kind must be postgresql, mysql or s3"},
		{"no host", pg(func(c *NewConnection) { c.Host = null.String{} }), "host is required"},
		{"bad port", pg(func(c *NewConnection) { c.Port = null.IntFrom(70000) }), "port must be 1–65535"},
		{"no database", pg(func(c *NewConnection) { c.Database = null.String{} }), "database is required"},
		{"no user", pg(func(c *NewConnection) { c.User = null.String{} }), "user is required"},
		{"host with port", pg(func(c *NewConnection) { c.Host = null.StringFrom("db:5432") }), "without a port"},
		{"host with a space", pg(func(c *NewConnection) { c.Host = null.StringFrom("db port=1") }), "without a port"},
		{"control character", pg(func(c *NewConnection) { c.User = null.StringFrom("u\x00") }), "control characters"},
		{"s3 without key", NewConnection{Name: "lake", Kind: "s3", SecretAccessKey: null.StringFrom("s")}, "accessKeyId is required"},
		{"s3 without secret", NewConnection{Name: "lake", Kind: "s3", AccessKeyID: null.StringFrom("k")}, "secretAccessKey is required"},
		{"s3 endpoint with credentials", NewConnection{
			Name: "lake", Kind: "s3", Endpoint: null.StringFrom("http://a:b@minio:9000"),
			AccessKeyID: null.StringFrom("k"), SecretAccessKey: null.StringFrom("s"),
		}, "credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Create(context.Background(), access, tc.req)
			if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("got %v, want %q", err, tc.err)
			}
		})
	}
}

// The secret is stored sealed (bound to the workspace and name), never returned, and opens again for
// reading the source; a connection in use can't be deleted.
func TestConnectionSecretIsSealed(t *testing.T) {
	repo, b := &fakeConnections{}, box(t)
	im := &Importer{box: b, rule: func(ip net.IP) bool { return !ip.IsLoopback() }}
	s := NewConnections(im, b, repo, fakeSources{using: 1})
	access := entities.WorkspaceAccess{Workspace: entities.Workspace{ID: 7}, UserID: 3}
	const plain = "s3cret-value"
	c, err := s.Create(context.Background(), access, NewConnection{
		Name: "Lake", Kind: "s3", Endpoint: null.StringFrom("https://203.0.113.9:9000"),
		AccessKeyID: null.StringFrom("key"), SecretAccessKey: null.StringFrom(plain),
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "lake" || c.Secret != "" || len(repo.rows) != 1 {
		t.Fatalf("%+v", c)
	}
	stored := repo.rows[0]
	if stored.Secret == "" || strings.Contains(stored.Secret, plain) || strings.Contains(stored.Secret, base64.StdEncoding.EncodeToString([]byte(plain))) {
		t.Fatalf("stored secret %q", stored.Secret)
	}
	for k, v := range stored.Params {
		if strings.Contains(strings.ToLower(k), "secret") || v == plain {
			t.Fatalf("secret in params: %v", stored.Params)
		}
	}
	if got, err := im.secret(stored); err != nil || got != plain {
		t.Fatalf("opened %q, %v", got, err)
	}
	// Bound to workspace and name: a copied row doesn't open.
	moved := stored
	moved.WorkspaceID = 8
	if _, err := im.secret(moved); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("moved row: %v", err)
	}
	for _, list := range [][]entities.Connection{mustList(t, s, access)} {
		if list[0].Secret != "" {
			t.Fatal("List returns the secret")
		}
	}
	if got, _ := s.Get(context.Background(), access, c.ID); got.Secret != "" {
		t.Fatal("Get returns the secret")
	}
	if _, err := s.Create(context.Background(), access, NewConnection{
		Name: "lake", Kind: "s3", AccessKeyID: null.StringFrom("k"), SecretAccessKey: null.StringFrom("s"),
	}); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("duplicate: %v", err)
	}
	// An endpoint the address rule refuses is refused at creation.
	if _, err := s.Create(context.Background(), access, NewConnection{
		Name: "local", Kind: "s3", Endpoint: null.StringFrom("http://127.0.0.1:9000"),
		AccessKeyID: null.StringFrom("k"), SecretAccessKey: null.StringFrom("s"),
	}); apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("private endpoint: %v", err)
	}
	if err := s.Delete(context.Background(), access, c.ID); apperr.KindOf(err) != apperr.KindConflict || !strings.Contains(err.Error(), "used by 1 imported source;") {
		t.Fatalf("in use: %v", err)
	}
	s.sources = fakeSources{}
	if err := s.Delete(context.Background(), access, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(context.Background(), access, c.ID); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatal(err)
	}
}

func mustList(t *testing.T, s *Connections, access entities.WorkspaceAccess) []entities.Connection {
	t.Helper()
	l, err := s.List(context.Background(), access)
	if err != nil || len(l) == 0 {
		t.Fatal(l, err)
	}
	return l
}

func TestDSNs(t *testing.T) {
	p := dbParams{Host: `db' port='1`, Port: 5432, Database: `d\`, User: `u"x y`, Password: `p'w\" s`}
	if got, want := postgresDSN(p), `host='db\' port=\'1' port='5432' dbname='d\\' user='u"x y' password='p\'w\\" s' connect_timeout='10'`; got != want {
		t.Errorf("postgres:\n got %s\nwant %s", got, want)
	}
	if got, want := mysqlDSN(p, p.Host), `host="db' port='1" port=5432 database="d\\" user="u\"x y" password="p'w\\\" s"`; got != want {
		t.Errorf("mysql:\n got %s\nwant %s", got, want)
	}
	p.HostAddrs = []string{"203.0.113.9", "2001:db8::9"}
	if got := postgresDSN(p); !strings.HasPrefix(got, `host='db\' port=\'1,db\' port=\'1' hostaddr='203.0.113.9,2001:db8::9' port='5432' `) {
		t.Errorf("pinned postgres: %s", got)
	}
	if got := mysqlDSN(p, p.HostAddrs[0]); !strings.HasPrefix(got, `host="203.0.113.9" port=5432 `) {
		t.Errorf("pinned mysql: %s", got)
	}
	r := redactor{}.with("", "pw", "x pw y")
	if got := r.redact(`at "x pw y": bad pw`); got != `at "***": bad ***` {
		t.Error(got)
	}
}
