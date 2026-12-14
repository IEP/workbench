package duck

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
)

func newEngine(t *testing.T) *Engine {
	t.Helper()
	cfg := &config.Config{DataDir: t.TempDir(), DuckDB: config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour}}
	e := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = e.Shutdown(context.Background()) })
	return e
}

// run runs one statement in a session and returns its error.
func run(t *testing.T, e *Engine, ws int64, access Access, sqlText string) error {
	t.Helper()
	return e.Session(context.Background(), ws, access, func(ctx context.Context, s *Session) error {
		_, err := s.Exec(ctx, sqlText)
		return err
	})
}

// mustRun runs an editor's statement, failing the test if it fails.
func mustRun(t *testing.T, e *Engine, ws int64, sqlText string) {
	t.Helper()
	if err := run(t, e, ws, ReadWrite, sqlText); err != nil {
		t.Fatalf("%s: %v", sqlText, err)
	}
}

// count is the rows of table t.
func count(t *testing.T, e *Engine, ws int64) int64 {
	t.Helper()
	var n int64
	err := e.Session(context.Background(), ws, Trusted, func(ctx context.Context, s *Session) error {
		return s.QueryRow(ctx, "SELECT count(*) FROM t", nil, &n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func refusedKind(t *testing.T, err error, want apperr.Kind, sqlText string) {
	t.Helper()
	if apperr.KindOf(err) != want {
		t.Errorf("%s: got %v (%T), want kind %v", sqlText, err, err, want)
	}
}

// Viewers change nothing, however the change is dressed up as a read.
func TestReadOnlyChangesNothing(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 1, "CREATE TABLE t AS SELECT range AS i FROM range(5)")
	mustRun(t, e, 1, "CREATE SEQUENCE s")

	// Statement types viewers may not run at all.
	for _, q := range []string{
		"DELETE FROM t",
		"INSERT INTO t VALUES (9)",
		"UPDATE t SET i = 0",
		"DROP TABLE t",
		"CREATE TABLE u (i INT)",
		"ALTER TABLE t RENAME TO u",
		"SET threads = 1",
		"BEGIN TRANSACTION",
		"ATTACH ':memory:' AS m",
		"EXPLAIN SELECT 1",
	} {
		refusedKind(t, run(t, e, 1, ReadOnly, q), apperr.KindForbidden, q)
	}
	// Reads that change data run, and are rolled back.
	for _, q := range []string{
		"WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d",
		"WITH d AS (INSERT INTO t VALUES (99) RETURNING *) SELECT * FROM d",
	} {
		_ = run(t, e, 1, ReadOnly, q)
		if n := count(t, e, 1); n != 5 {
			t.Fatalf("%s changed the table: %d rows", q, n)
		}
	}
	// Several statements are refused before any runs.
	refusedKind(t, run(t, e, 1, ReadOnly, "SELECT 1; DELETE FROM t"), apperr.KindInvalid, "multi")
	refusedKind(t, run(t, e, 1, ReadWrite, "SELECT 1; DELETE FROM t"), apperr.KindInvalid, "multi")
	if n := count(t, e, 1); n != 5 {
		t.Fatalf("multi-statement ran: %d rows", n)
	}
}

// Editors change tables but not the engine.
func TestReadWriteRefusesEngineStatements(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 1, "CREATE TABLE t AS SELECT 1 AS i")
	mustRun(t, e, 1, "INSERT INTO t VALUES (2)")
	mustRun(t, e, 1, "CREATE MACRO m(p) AS TABLE SELECT * FROM t WHERE i > p")
	files := e.FilesDir(1)
	if err := os.WriteFile(filepath.Join(files, "x.csv"), []byte("i\n9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"ATTACH ':memory:' AS m2",
		"DETACH memory",
		// Paths inside the workspace's files directory pass the lockdown: the gate must refuse these.
		"COPY t TO " + String(filepath.Join(files, "x.csv")),
		"COPY t FROM " + String(filepath.Join(files, "x.csv")),
		"SET memory_limit = '100GB'",
		"SET VARIABLE x = 1",
		"RESET threads",
		"LOAD httpfs",
		"INSTALL httpfs",
		"PRAGMA enable_profiling",
		"BEGIN TRANSACTION",
		"CHECKPOINT",
		"EXPORT DATABASE " + String(filepath.Join(files, "dump")),
		"USE memory",
		"CALL force_checkpoint()",
		// EXPLAIN ANALYZE runs what it wraps: the wrapped statement's type would go unchecked.
		"EXPLAIN ANALYZE COPY t TO " + String(filepath.Join(files, "y.csv")),
		"EXPLAIN ANALYZE INSERT INTO t VALUES (3)",
		"EXPLAIN ANALYZE DELETE FROM t",
		"EXPLAIN SELECT 1",
	} {
		// Refused by the gate itself (Forbidden), before the lockdown would have to.
		refusedKind(t, run(t, e, 1, ReadWrite, q), apperr.KindForbidden, q)
	}
	if _, err := os.Stat(filepath.Join(files, "y.csv")); err == nil {
		t.Error("y.csv was written")
	}
	// Preparing EXPORT DATABASE creates its (empty) target directory, inside the files directory only:
	// nothing is exported.
	if entries, _ := os.ReadDir(filepath.Join(files, "dump")); len(entries) > 0 {
		t.Errorf("export wrote %d files", len(entries))
	}
	if n := count(t, e, 1); n != 2 {
		t.Errorf("t has %d rows, want 2", n)
	}
}

// No SQL reaches files outside the workspace's files directory, whatever the session's access.
func TestFilesStayInsideTheWorkspace(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 2, "CREATE TABLE secret AS SELECT 'other workspace' AS s")
	if err := e.Forget(2); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(e.root), "outside.csv")
	if err := os.WriteFile(outside, []byte("s\nTOP SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRun(t, e, 1, "SELECT 1") // opens workspace 1
	inside := filepath.Join(e.FilesDir(1), "in.csv")
	if err := os.WriteFile(inside, []byte("x\n1\n2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := func() int64 {
		var n int64
		err := e.Session(context.Background(), 1, ReadOnly, func(ctx context.Context, s *Session) error {
			return s.QueryRow(ctx, "SELECT count(*) FROM read_csv("+String(inside)+")", nil, &n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}(); n != 2 {
		t.Fatalf("reading the workspace's own file: %d rows", n)
	}

	other := e.databasePath(2)
	for _, q := range []string{
		"SELECT * FROM read_csv(" + String(outside) + ")",
		"SELECT * FROM read_csv(" + String(e.FilesDir(1)+"/../../../outside.csv") + ")",
		"SELECT * FROM read_text(" + String(other) + ")",
		"ATTACH " + String(other) + " AS o",
		"COPY (SELECT 1) TO " + String(filepath.Join(filepath.Dir(e.root), "out.csv")),
		"SELECT * FROM read_csv('https://example.com/a.csv')",
		"SET GLOBAL enable_external_access = true",
		"SET GLOBAL allowed_directories = ['/']",
	} {
		// Even the server's own SQL can't: the instance is locked down.
		if err := run(t, e, 1, Trusted, q); err == nil {
			t.Errorf("%s: allowed", q)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.root), "out.csv")); err == nil {
		t.Error("COPY wrote outside the workspace")
	}
}

func TestStream(t *testing.T) {
	e := newEngine(t)
	var got []string
	err := e.Session(context.Background(), 1, ReadOnly, func(ctx context.Context, s *Session) error {
		return s.Stream(ctx, "SELECT json_array(range, CAST($p AS INTEGER))::VARCHAR FROM range(5000000000)",
			Params{"p": "7", "unused": "x"}, func(v string) bool {
				got = append(got, v)
				return len(got) < 3000
			})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3000 || got[0] != "[0,7]" || got[2999] != "[2999,7]" {
		t.Fatalf("got %d rows: %q … %q", len(got), got[0], got[len(got)-1])
	}

	// Cancelling interrupts a query that hasn't produced a row yet.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = e.Session(ctx, 1, ReadOnly, func(ctx context.Context, s *Session) error {
		return s.Stream(ctx, "SELECT max(hash(range))::VARCHAR FROM range(50000000000)", nil, func(string) bool { return true })
	})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}

	err = e.Session(context.Background(), 1, ReadOnly, func(ctx context.Context, s *Session) error {
		return s.Stream(ctx, "SELECT 'a'; SELECT 'b'", nil, func(string) bool { return true })
	})
	refusedKind(t, err, apperr.KindInvalid, "multi stream")

	err = e.Session(context.Background(), 1, ReadOnly, func(ctx context.Context, s *Session) error {
		return s.Stream(ctx, "SELECT * FROM missing", nil, func(string) bool { return true })
	})
	var de *Error
	if !errors.As(err, &de) || de.Kind != "Catalog" || !strings.Contains(de.Message, "missing") {
		t.Fatalf("missing table: %#v", err)
	}
}

// What an editor's session leaves behind (temporary tables) isn't seen by the next session.
func TestSessionStateDoesNotLeak(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 1, "CREATE TEMP TABLE scratch AS SELECT 1 AS i")
	for range 5 {
		if err := run(t, e, 1, ReadWrite, "SELECT * FROM scratch"); err == nil {
			t.Fatal("a temporary table outlived its session")
		}
	}
}

func TestRemoveAndIdleClose(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 3, "CREATE TABLE t AS SELECT 1 AS i")

	// Closed (as when idle), then opened again with its data.
	if err := e.Forget(3); err != nil {
		t.Fatal(err)
	}
	if n := count(t, e, 3); n != 1 {
		t.Fatalf("after reopening: %d", n)
	}

	if err := e.Remove(3); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.Dir(3)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("files left: %v", err)
	}
	refusedKind(t, run(t, e, 3, ReadOnly, "SELECT 1"), apperr.KindNotFound, "removed")
}

// The server's EXPLAIN runs only around a checked SELECT, and never analyzes.
func TestExplain(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 1, "CREATE TABLE t AS SELECT range AS i FROM range(5)")
	err := e.Session(context.Background(), 1, ReadOnly, func(ctx context.Context, s *Session) error {
		plan, err := s.Explain(ctx, "SELECT * FROM t WHERE i > CAST($p AS INTEGER)", Params{"p": "1"})
		if err != nil || !strings.Contains(plan, "SEQ_SCAN") {
			t.Fatalf("plan %q: %v", plan, err)
		}
		_, err = s.Explain(ctx, "DELETE FROM t", nil)
		refusedKind(t, err, apperr.KindForbidden, "explain delete")
		_, err = s.Explain(ctx, "ANALYZE SELECT 1", nil)
		if err == nil {
			t.Error("explain of non-select allowed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, e, 1); n != 5 {
		t.Fatalf("explain changed data: %d", n)
	}
}

func TestErrorKinds(t *testing.T) {
	e := newEngine(t)
	err := run(t, e, 1, ReadOnly, "SELECT nope FROM range(1)")
	var de *Error
	if !errors.As(err, &de) || de.Kind != "Binder" || strings.HasPrefix(de.Message, "Binder Error") {
		t.Fatalf("%#v", err)
	}
	err = run(t, e, 1, ReadOnly, "SELEC 1")
	if !errors.As(err, &de) || de.Kind != "Parser" {
		t.Fatalf("%#v", err)
	}
}

// A database nobody uses is closed by itself, and opens again when used.
func TestIdleDatabasesClose(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), DuckDB: config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: 20 * time.Millisecond}}
	e := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = e.Shutdown(context.Background()) })
	mustRun(t, e, 1, "CREATE TABLE t AS SELECT 1 AS i")
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.mu.Lock()
		n := len(e.open)
		e.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle database still open")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := count(t, e, 1); n != 1 {
		t.Fatalf("reopened: %d rows", n)
	}
}
