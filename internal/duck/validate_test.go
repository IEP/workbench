package duck

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/apperr"
)

func TestValidateLocatesErrors(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 1, "CREATE TABLE t(a INT, b VARCHAR)")
	long := strings.Repeat("a + 1 AS c, ", 20)
	for _, tc := range []struct {
		sql, at string
		kind    string
	}{
		{"SELECT x FROM t", "x", "Binder"},
		{"SELECT a\nFROM t\nWHERE nope = 1", "nope", "Binder"},
		{"SELECT 'héllo日本', x FROM t", "x", "Binder"},
		{"SELECT\n\ta,\n\t\tx FROM t", "x", "Binder"},
		{"SELECT a, " + long + "x, " + long + "1 FROM t", "x", "Binder"},
		{"SELECT a, " + long + "x FROM t", "x", "Binder"},
		{"SELECT a FROM missing", "missing", "Catalog"},
		{"SELECT lenx(b) FROM t", "lenx(b)", "Catalog"},
		{"SELECT a FROM t ORDER BY", "BY", "Parser"},
		{`SELECT "no such" FROM t`, `"no such"`, "Binder"},
	} {
		err := e.Validate(context.Background(), 1, ReadOnly, tc.sql)
		var de *Error
		if !errors.As(err, &de) {
			t.Fatalf("%q: got %v", tc.sql, err)
		}
		if de.Kind != tc.kind || strings.Contains(de.Detail(), "LINE") {
			t.Errorf("%q: kind %s, detail %q", tc.sql, de.Kind, de.Detail())
		}
		start, end, ok := de.Location(tc.sql)
		if !ok || tc.sql[start:end] != tc.at {
			t.Errorf("%q: located %q (%v), want %q\n%s", tc.sql, tc.sql[start:end], ok, tc.at, de.Message)
		}
	}
}

func TestValidateRunsNothing(t *testing.T) {
	e := newEngine(t)
	mustRun(t, e, 1, "CREATE TABLE t(a INT)")
	for _, q := range []string{"INSERT INTO t VALUES (1)", "CREATE TABLE u AS SELECT 1", "DROP TABLE t"} {
		if err := e.Validate(context.Background(), 1, ReadWrite, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if n := count(t, e, 1); n != 0 {
		t.Fatalf("rows: %d", n)
	}
	if err := run(t, e, 1, ReadOnly, "SELECT * FROM u"); err == nil {
		t.Fatal("u was created")
	}
	err := e.Validate(context.Background(), 1, ReadOnly, "INSERT INTO t VALUES (1)")
	if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindForbidden {
		t.Fatalf("viewer insert: %v", err)
	}
	if err := e.Validate(context.Background(), 1, ReadOnly, "SELECT CAST($n AS INT) + a FROM t"); err != nil {
		t.Fatalf("parameter: %v", err)
	}
}
