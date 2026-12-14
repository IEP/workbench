package query

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

type env struct {
	svc    *Service
	editor entities.WorkspaceAccess
	viewer entities.WorkspaceAccess
}

func newEnv(t *testing.T) env {
	t.Helper()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour},
		Query: config.Query{
			MaxResultRows: 1000, MaxExecutionTimeSeconds: 30, MaxExportRows: 100,
			MaxExportBytes: 1 << 20, WarnRows: 50,
		},
	}
	engine := duck.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	ws := entities.Workspace{ID: 1}
	return env{
		svc:    NewService(engine, cfg),
		editor: entities.WorkspaceAccess{Workspace: ws, UserID: 1, Role: entities.RoleEditor},
		viewer: entities.WorkspaceAccess{Workspace: ws, UserID: 2, Role: entities.RoleViewer},
	}
}

type sink struct {
	id      string
	columns []string
	types   []string
	rows    []string
	headers int
}

func (s *sink) Header(id string, columns, types []string) error {
	s.id, s.columns, s.types = id, columns, types
	s.headers++
	return nil
}

func (s *sink) Rows(rows [][]byte) error {
	for _, r := range rows {
		s.rows = append(s.rows, string(r))
	}
	return nil
}

func (e env) run(t *testing.T, access entities.WorkspaceAccess, sql string) {
	t.Helper()
	if _, err := e.svc.Stream(context.Background(), access, Run{SQL: sql}, &sink{}); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func TestStreamEncodesValuesForJavaScript(t *testing.T) {
	e := newEnv(t)
	var s sink
	out, err := e.svc.Stream(context.Background(), e.viewer, Run{
		SQL: `
		SELECT 9007199254740993::BIGINT AS big, 1.50::DECIMAL(18,2) AS dec, 'nan'::DOUBLE AS nan, 2.5::DOUBLE AS f,
		       'a"b' AS s, NULL::INTEGER AS n, [1, 2] AS l, {'k': 1} AS st, DATE '2024-01-02' AS d, 1 AS id, 2 AS id;`,
		QueryID: "q-1",
	}, &s)
	if err != nil {
		t.Fatal(err)
	}
	if out.Rows != 1 || out.Truncated || out.Failed || s.id != "ws1-q-1" {
		t.Fatalf("%+v %q", out, s.id)
	}
	if strings.Join(s.columns, ",") != "big,dec,nan,f,s,n,l,st,d,id,id_1" || s.types[0] != "BIGINT" || s.types[1] != "DECIMAL(18,2)" {
		t.Fatalf("header %v %v", s.columns, s.types)
	}
	var row []any
	if err := json.Unmarshal([]byte(s.rows[0]), &row); err != nil {
		t.Fatalf("%s: %v", s.rows[0], err)
	}
	want := `["9007199254740993","1.50","NaN",2.5,"a\"b",null,[1,2],{"k":1},"2024-01-02",1,2]`
	if s.rows[0] != want {
		t.Fatalf("row\n got %s\nwant %s", s.rows[0], want)
	}
}

func TestStreamCapsAndTruncates(t *testing.T) {
	e := newEnv(t)
	var s sink
	out, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: "SELECT range FROM range(100000000000)", Limit: 1200}, &s)
	if err != nil {
		t.Fatal(err)
	}
	// The server's cap (1000) wins over the asked limit.
	if out.Rows != 1000 || !out.Truncated || len(s.rows) != 1000 {
		t.Fatalf("%+v %d", out, len(s.rows))
	}
	s = sink{}
	out, err = e.svc.Stream(context.Background(), e.viewer, Run{SQL: "SELECT range FROM range(3)", Limit: 3}, &s)
	if err != nil || out.Rows != 3 || out.Truncated {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestStreamParamsRolesAndErrors(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE sales AS SELECT * FROM (VALUES ('North', 10), ('South', 5)) v(region, amount)")

	var s sink
	_, err := e.svc.Stream(context.Background(), e.viewer, Run{
		SQL: "SELECT sum(amount) AS total FROM sales WHERE region = {r:VARCHAR}", Params: map[string]string{"r": "North", "unused": "x"},
	}, &s)
	if err != nil || len(s.rows) != 1 || s.rows[0] != `["10"]` {
		t.Fatalf("%v %v", s.rows, err)
	}
	// A statement that isn't a query runs for its effect, with an empty header.
	s = sink{}
	out, err := e.svc.Stream(context.Background(), e.editor, Run{SQL: "INSERT INTO sales VALUES ('East', 1)"}, &s)
	if err != nil || s.headers != 1 || len(s.columns) != 0 || out.Rows != 0 {
		t.Fatalf("%+v %+v %v", out, s, err)
	}
	// Viewers can't change anything.
	_, err = e.svc.Stream(context.Background(), e.viewer, Run{SQL: "DELETE FROM sales"}, &sink{})
	if apperr.KindOf(err) != apperr.KindForbidden {
		t.Fatalf("viewer delete: %v", err)
	}
	// Bad SQL is DuckDB's error, before any output.
	_, err = e.svc.Stream(context.Background(), e.viewer, Run{SQL: "SELECT nope FROM sales"}, &sink{})
	var de *duck.Error
	if !errors.As(err, &de) || de.Kind != "Binder" {
		t.Fatalf("bad sql: %#v", err)
	}
	// A failure while rows stream is the outcome's.
	s = sink{}
	out, err = e.svc.Stream(context.Background(), e.viewer, Run{SQL: "SELECT CASE WHEN range < 500 THEN range ELSE error('boom') END FROM range(10000)"}, &s)
	if err != nil || !out.Failed || !strings.Contains(out.Error, "boom") {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestCancel(t *testing.T) {
	e := newEnv(t)
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: "SELECT max(hash(range)) FROM range(100000000000)", QueryID: "slow"}, &sink{})
		done <- err
	}()
	deadline := time.After(10 * time.Second)
	for {
		// Another workspace can't stop it.
		e.svc.Cancel(entities.WorkspaceAccess{Workspace: entities.Workspace{ID: 2}}, "slow")
		e.svc.Cancel(e.viewer, "slow")
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled query: %v", err)
			}
			return
		case <-deadline:
			t.Fatal("not cancelled")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestExport(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	var id string
	f, _ := ParseExportFormat("csv")
	err := e.svc.Export(context.Background(), e.viewer, "SELECT range AS i, 'x' AS s FROM range(3) WHERE range < {n:INTEGER}", f, "ex",
		map[string]string{"n": "2"}, func(q string) error { id = q; return nil }, &buf)
	if err != nil || buf.String() != "i,s\n0,x\n1,x\n" || id != "ws1-ex" {
		t.Fatalf("%q %q %v", buf.String(), id, err)
	}
	// More rows than the cap: an error, never a file cut short.
	buf.Reset()
	err = e.svc.Export(context.Background(), e.viewer, "SELECT * FROM range(101)", f, "", nil, func(string) error { return nil }, &buf)
	if apperr.KindOf(err) != apperr.KindTooLarge || buf.Len() != 0 {
		t.Fatalf("%v %d", err, buf.Len())
	}
	// Only queries.
	err = e.svc.Export(context.Background(), e.editor, "CREATE TABLE x (i INT)", f, "", nil, func(string) error { return nil }, &buf)
	if apperr.KindOf(err) != apperr.KindInvalid {
		t.Fatalf("non-query export: %v", err)
	}
	pq, _ := ParseExportFormat("parquet")
	buf.Reset()
	if err := e.svc.Export(context.Background(), e.viewer, "SELECT 1 AS a", pq, "", nil, func(string) error { return nil }, &buf); err != nil || !bytes.HasPrefix(buf.Bytes(), []byte("PAR1")) {
		t.Fatalf("parquet: %v", err)
	}
}

func TestEstimateAndSmall(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE big AS SELECT range AS i FROM range(100)")
	est, err := e.svc.Estimate(context.Background(), e.viewer, "SELECT * FROM big", nil)
	if err != nil || !est.Known || est.Rows != 100 || !est.Large || len(est.Tables) != 1 || est.Tables[0].Table != "big" {
		t.Fatalf("%+v %v", est, err)
	}
	est, err = e.svc.Estimate(context.Background(), e.viewer, "SELECT * FROM missing", nil)
	if err != nil || est.Known || !strings.HasPrefix(est.Note, "No estimate: ") {
		t.Fatalf("%+v %v", est, err)
	}

	res, err := e.svc.RunSmall(context.Background(), e.viewer, "SELECT count(*) AS n, 'a\tb' AS s FROM big", nil)
	if err != nil || len(res.Rows) != 1 || res.Columns[0].Name != "n" {
		t.Fatalf("%+v %v", res, err)
	}
	text, err := e.svc.RunText(context.Background(), e.editor, "SELECT i, NULL AS z FROM big ORDER BY i", 2, nil)
	if err != nil || text != "i\tz\n0\tNULL\n1\tNULL\n… (more rows not shown)" {
		t.Fatalf("%q %v", text, err)
	}
	// RunText reads only, whatever the role.
	if _, err := e.svc.RunText(context.Background(), e.editor, "DROP TABLE big", 2, nil); apperr.KindOf(err) != apperr.KindForbidden {
		t.Fatalf("RunText drop: %v", err)
	}
}

// Statements DuckDB types as SELECT but that aren't plain queries stream like queries.
func TestStreamSelectLikeStatements(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE t AS SELECT range AS i, 'x' || range AS s FROM range(3)")
	for _, sql := range []string{
		"DESCRIBE t", "SHOW TABLES", "SUMMARIZE t", "SELECT * FROM pragma_table_info('t')", "FROM t", "VALUES (1, 'a'), (2, 'b')",
		"SELECT * FROM t;", "SELECT * FROM t -- trailing comment",
	} {
		var s sink
		out, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: sql}, &s)
		if err != nil || out.Failed || out.Rows == 0 || len(s.columns) == 0 {
			t.Errorf("%s: %+v %v %v", sql, out, s.columns, err)
		}
	}
}

// PRAGMA can't be read as a subquery: refused, pointing at the table-function form.
func TestStreamRefusesPragma(t *testing.T) {
	e := newEnv(t)
	e.run(t, e.editor, "CREATE TABLE t (i INTEGER)")
	_, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: "/* c */ pragma table_info('t')"}, &sink{})
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "pragma_table_info") {
		t.Fatalf("%v", err)
	}
}

func TestFiniteJSON(t *testing.T) {
	for in, want := range map[string]string{
		`[1,NaN,"NaN",{"k":[Infinity,-Infinity]}]`: `[1,"NaN","NaN",{"k":["Infinity","-Infinity"]}]`,
		`["say \"NaN\" Infinity",2]`:               `["say \"NaN\" Infinity",2]`,
		`[1.5,null]`:                               `[1.5,null]`,
	} {
		if got := finiteJSON(in); got != want || !json.Valid([]byte(got)) {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

// The row cap wraps the query; its order survives.
func TestStreamKeepsOrder(t *testing.T) {
	e := newEnv(t)
	var s sink
	_, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: "SELECT range AS i FROM range(3000000) ORDER BY i DESC", Limit: 5}, &s)
	if err != nil || strings.Join(s.rows, ",") != `["2999999"],["2999998"],["2999997"],["2999996"],["2999995"]` {
		t.Fatalf("%v %v", s.rows, err)
	}
}

// Every row is valid JSON, whatever the types: DuckDB's own all-types table, nested non-finite floats
// included.
func TestStreamAllTypesIsValidJSON(t *testing.T) {
	e := newEnv(t)
	var s sink
	out, err := e.svc.Stream(context.Background(), e.viewer, Run{SQL: `
		SELECT * FROM test_all_types()
		UNION ALL BY NAME SELECT ['nan'::DOUBLE, 'inf'::DOUBLE, 1.5] AS double_array`}, &s)
	if err != nil || out.Failed || out.Rows == 0 {
		t.Fatalf("%+v %v", out, err)
	}
	for i, r := range s.rows {
		if !json.Valid([]byte(r)) {
			t.Errorf("row %d isn't valid JSON: %.300s", i, r)
		}
	}
}
