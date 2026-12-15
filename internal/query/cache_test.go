package query

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

// store runs sql as a notebook cell does, keeping the result.
func (e env) store(t *testing.T, access entities.WorkspaceAccess, sql string, params map[string]string) Outcome {
	t.Helper()
	out, err := e.svc.Stream(context.Background(), access, Run{SQL: sql, Params: params, Store: true}, &sink{})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return out
}

// cached is the kept result of sql, or nil when there is none.
func (e env) cached(t *testing.T, access entities.WorkspaceAccess, sql string, params map[string]string) (*sink, Outcome) {
	t.Helper()
	var s sink
	out, err := e.svc.Stream(context.Background(), access, Run{SQL: sql, Params: params, CachedOnly: true}, &s)
	if e, ok := apperr.As(err); ok && e.Kind == apperr.KindNotFound {
		return nil, out
	}
	if err != nil {
		t.Fatalf("cached %s: %v", sql, err)
	}
	return &s, out
}

func TestCachedResultIsServedUntilTheDataChanges(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE t AS SELECT range AS n FROM range(1200)")
	const q = "SELECT n, n * 2 AS d FROM t ORDER BY n"
	if s, _ := e.cached(t, e.viewer, q, nil); s != nil {
		t.Fatal("served a result that was never kept")
	}

	before := time.Now()
	e.store(t, e.editor, q, nil)
	s, out := e.cached(t, e.viewer, q, nil)
	if s == nil {
		t.Fatal("no kept result after a run")
	}
	if !slices.Equal(s.columns, []string{"n", "d"}) || len(s.rows) != 1000 || s.rows[1] != `["1","2"]` {
		t.Fatalf("replayed %v, %d rows, second %q", s.columns, len(s.rows), s.rows[1])
	}
	if !out.Truncated || out.Rows != 1000 || !out.CachedAt.Valid || out.CachedAt.Time.Before(before.Add(-time.Second)) {
		t.Fatalf("outcome %+v", out)
	}

	// Plain reads, by anyone, leave it valid.
	e.run(t, e.editor, "SELECT count(*) FROM t")
	if s, _ := e.cached(t, e.viewer, q, nil); s == nil {
		t.Fatal("a SELECT invalidated the kept result")
	}

	// A data change by an editor's SQL is a miss.
	e.run(t, e.editor, "INSERT INTO t VALUES (5000)")
	if s, _ := e.cached(t, e.viewer, q, nil); s != nil {
		t.Fatal("served a result from before an INSERT")
	}

	// So is one by the server itself (imports, refreshes, analyses).
	e.store(t, e.editor, q, nil)
	err := e.svc.engine.Session(context.Background(), 1, duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		_, err := ses.Exec(ctx, "CREATE TABLE imported AS SELECT 1 AS x")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := e.cached(t, e.viewer, q, nil); s != nil {
		t.Fatal("served a result from before an import")
	}

	// And one hidden in a SELECT's CTE (which Stream refuses, but a session would run).
	e.store(t, e.editor, q, nil)
	err = e.svc.engine.Session(context.Background(), 1, duck.ReadWrite, func(ctx context.Context, ses *duck.Session) error {
		rows, err := ses.Query(ctx, "WITH d AS (DELETE FROM t WHERE n = 5000 RETURNING n) SELECT * FROM d")
		if err != nil {
			return err
		}
		return rows.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := e.cached(t, e.viewer, q, nil); s != nil {
		t.Fatal("served a result from before a DELETE in a CTE")
	}
}

func TestCacheKeyIsWhatRan(t *testing.T) {
	e := newEnv(t)
	const q = "SELECT {region:VARCHAR} AS r"
	e.store(t, e.viewer, q, map[string]string{"region": "eu", "other": "1"})

	if s, _ := e.cached(t, e.viewer, q, map[string]string{"region": "eu", "other": "2"}); s == nil || s.rows[0] != `["eu"]` {
		t.Fatalf("a value the SQL doesn't use made a miss: %+v", s)
	}
	if s, _ := e.cached(t, e.viewer, q, map[string]string{"region": "us"}); s != nil {
		t.Fatal("served another value's result")
	}
	if s, _ := e.cached(t, e.viewer, q+" ", map[string]string{"region": "eu"}); s != nil {
		t.Fatal("served another SQL's result")
	}
	var s sink
	_, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: q, Params: map[string]string{"region": "eu"}, Limit: 5, CachedOnly: true}, &s)
	if !errors.Is(err, errNoCachedResult) {
		t.Fatalf("served another limit's result: %v", err)
	}
}

func TestOnlyWholeResultsAreKept(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE t (n INTEGER)")

	// Not a statement's effect.
	e.store(t, e.editor, "INSERT INTO t VALUES (1)", nil)
	if s, _ := e.cached(t, e.editor, "INSERT INTO t VALUES (1)", nil); s != nil {
		t.Fatal("kept a statement's empty result")
	}

	// Not a query that failed after it started.
	const failing = "SELECT CASE WHEN range < 900 THEN range ELSE error('boom') END FROM range(2000)"
	out := e.store(t, e.viewer, failing, nil)
	if !out.Failed {
		t.Fatalf("expected the query to fail: %+v", out)
	}
	if s, _ := e.cached(t, e.viewer, failing, nil); s != nil {
		t.Fatal("kept a failed result")
	}

	// Not a cancelled one.
	const slow = "SELECT range FROM range(100000)"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, _ = e.svc.Stream(ctx, e.viewer, Run{SQL: slow, Store: true}, cancelling{cancel})
	if s, _ := e.cached(t, e.viewer, slow, nil); s != nil {
		t.Fatal("kept a cancelled result")
	}
}

// cancelling cancels its run on the first rows.
type cancelling struct{ cancel context.CancelFunc }

func (c cancelling) Header(string, []string, []string) error { return nil }
func (c cancelling) Rows([]string) error                     { c.cancel(); return nil }

func TestDataVersionOutlivesTheServer(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{DataDir: dir, DuckDB: config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 1, IdleClose: time.Hour}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	first := duck.New(cfg, log)
	v1, err := first.DataVersion(1)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Shutdown(context.Background())

	second := duck.New(cfg, log)
	defer func() { _ = second.Shutdown(context.Background()) }()
	if v2, err := second.DataVersion(1); err != nil || v2 != v1 {
		t.Fatalf("version %q after a restart, was %q (%v)", v2, v1, err)
	}
}

func TestCachedResultOfAnotherEncodingIsAMiss(t *testing.T) {
	e := newEnv(t)
	const q = "SELECT 1 AS one"
	e.store(t, e.viewer, q, nil)
	path := e.svc.cache.path(1, cacheKey(q, nil, 1000))
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(b), `"encoding":"`+encoding()+`"`, `"encoding":"0"`, 1)
	if old == string(b) {
		t.Fatal("no encoding in the entry")
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.cached(t, e.viewer, q, nil); s != nil {
		t.Fatal("served an entry another server version encoded")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept an entry that can't be served")
	}
}

func TestCachedResultIsExactlyTheLiveOne(t *testing.T) {
	e := newEnv(t)
	const q = `
		SELECT * FROM test_all_types()
		UNION ALL BY NAME SELECT ['nan'::DOUBLE, 'inf'::DOUBLE, 1.5] AS double_array`
	var live sink
	if _, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: q, Store: true}, &live); err != nil {
		t.Fatal(err)
	}
	kept, _ := e.cached(t, e.viewer, q, nil)
	if kept == nil {
		t.Fatal("not kept")
	}
	if !slices.Equal(kept.columns, live.columns) || !slices.Equal(kept.types, live.types) {
		t.Fatalf("header differs:\n%v %v\n%v %v", kept.columns, kept.types, live.columns, live.types)
	}
	if !slices.Equal(kept.rows, live.rows) {
		t.Fatalf("rows differ: %d kept, %d live", len(kept.rows), len(live.rows))
	}
}
