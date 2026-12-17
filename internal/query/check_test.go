package query

import (
	"context"
	"testing"
)

func TestCheck(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE orders(id INT, region VARCHAR, amount DOUBLE)")
	ctx := context.Background()
	for _, tc := range []struct {
		name, sql string
		// Want no problem when kind is "".
		kind      string
		line, col int64
		length    int
	}{
		{name: "valid", sql: "SELECT region, sum(amount) FROM orders GROUP BY region"},
		{name: "blank", sql: "  \n"},
		{name: "syntax", sql: "SELECT id\nFROM orders\nORDER BY", kind: "Parser", line: 3, col: 7, length: 2},
		{name: "unknown column", sql: "SELECT id,\n  regoin\nFROM orders", kind: "Binder", line: 2, col: 3, length: 6},
		{name: "unknown table", sql: "SELECT * FROM ordres", kind: "Catalog", line: 1, col: 15, length: 6},
		{name: "parameters", sql: "SELECT * FROM orders WHERE region = {region:VARCHAR} AND amount > {min:DOUBLE}"},
		{
			name: "after a placeholder", sql: "SELECT {n:INTEGER} + 1, nope FROM orders",
			kind: "Binder", line: 1, col: 25, length: 4,
		},
		{name: "wide characters", sql: "SELECT '日本', nope FROM orders", kind: "Binder", line: 1, col: 14, length: 4},
		{name: "two statements", sql: "SELECT 1; SELECT 2", kind: "Invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps, err := e.svc.Check(ctx, e.editor, tc.sql, tc.sql)
			if err != nil {
				t.Fatal(err)
			}
			if tc.kind == "" {
				if len(ps) != 0 {
					t.Fatalf("problems: %+v", ps)
				}
				return
			}
			if len(ps) != 1 {
				t.Fatalf("problems: %+v", ps)
			}
			p := ps[0]
			if p.Kind != tc.kind || p.Message == "" {
				t.Fatalf("problem: %+v", p)
			}
			if tc.line == 0 {
				if p.Line.Valid {
					t.Fatalf("has a position: %+v", p)
				}
				return
			}
			if p.Line.Int64 != tc.line || p.Column.Int64 != tc.col || p.Length != tc.length {
				t.Fatalf("at %d:%d+%d, want %d:%d+%d (%s)", p.Line.Int64, p.Column.Int64, p.Length, tc.line, tc.col, tc.length, p.Message)
			}
		})
	}
}

func TestCheckFollowsTheRole(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE t(a INT)")
	ctx := context.Background()
	if ps, err := e.svc.Check(ctx, e.editor, "INSERT INTO t VALUES (1)", "INSERT INTO t VALUES (1)"); err != nil || len(ps) != 0 {
		t.Fatalf("editor: %+v %v", ps, err)
	}
	ps, err := e.svc.Check(ctx, e.viewer, "INSERT INTO t VALUES (1)", "INSERT INTO t VALUES (1)")
	if err != nil || len(ps) != 1 || ps[0].Kind != "Forbidden" {
		t.Fatalf("viewer: %+v %v", ps, err)
	}
	// Checking ran nothing.
	res, err := e.svc.RunSmall(ctx, e.viewer, "SELECT count(*) FROM t", nil)
	if err != nil || string(res.Rows[0]) != `["0"]` {
		t.Fatalf("rows: %s %v", res.Rows, err)
	}
}

func TestCheckPositionsInCompiledSQL(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE t(a INT)")
	ctx := context.Background()
	for _, tc := range []struct {
		name, source, compiled string
		col                    int64
		located                bool
	}{
		{"CTEs first", "SELECT nope FROM up", "WITH \"up\" AS (\nSELECT a FROM t\n)\nSELECT nope FROM up", 8, true},
		{
			"into its WITH", "WITH x AS (SELECT 1) SELECT nope FROM up, x",
			"WITH\n\"up\" AS (\nSELECT a FROM t\n),\n x AS (SELECT 1) SELECT nope FROM up, x", 29, true,
		},
		{
			"wrapped", "WITH RECURSIVE r AS (SELECT 1) SELECT nope FROM up, r",
			"WITH \"up\" AS (\nSELECT a FROM t\n)\nSELECT * FROM (\nWITH RECURSIVE r AS (SELECT 1) SELECT nope FROM up, r\n)", 39, true,
		},
		{"in a cell it reads", "SELECT a FROM up", "WITH \"up\" AS (\nSELECT nope FROM t\n)\nSELECT a FROM up", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps, err := e.svc.Check(ctx, e.editor, tc.compiled, tc.source)
			if err != nil || len(ps) != 1 {
				t.Fatalf("%+v %v", ps, err)
			}
			p := ps[0]
			if p.Line.Valid != tc.located || (tc.located && (p.Line.Int64 != 1 || p.Column.Int64 != tc.col || p.Length != 4)) {
				t.Fatalf("at %v:%v+%d, want 1:%d (%s)", p.Line, p.Column, p.Length, tc.col, p.Message)
			}
		})
	}
}
