package tabular

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/duck"
)

// session runs fn in a trusted session of a fresh workspace database, with files written to its files
// directory first.
func session(t *testing.T, files map[string]string, fn func(ctx context.Context, s *duck.Session) error) {
	t.Helper()
	cfg := &config.Config{DataDir: t.TempDir(), DuckDB: config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour}}
	e := duck.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = e.Shutdown(context.Background()) })
	if err := os.MkdirAll(e.FilesDir(1), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(e.FilesDir(1), name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Session(context.Background(), 1, duck.Trusted, fn); err != nil {
		t.Fatal(err)
	}
}

func cells(rows [][]null.String) [][]string {
	var out [][]string
	for _, r := range rows {
		var line []string
		for _, c := range r {
			line = append(line, c.ValueOr("<null>"))
		}
		out = append(out, line)
	}
	return out
}

func TestDescribeSampleAndRetype(t *testing.T) {
	files := map[string]string{
		"a.csv":   "Title\nid;name;price\n1;apple;1,5\n2;pear;oops\n3;fig;\n",
		"b.jsonl": "{\"n\": 1.5, \"tags\": [1, 2]}\n{\"n\": \"NaN\", \"tags\": null}\n",
	}
	session(t, files, func(ctx context.Context, s *duck.Session) error {
		from, err := Read("csv", filepath.Join(s.Files, "a.csv"), Resolved(1, true, ";"), nil, nil)
		if err != nil {
			return err
		}
		cols, err := Describe(ctx, s, from)
		if err != nil {
			return err
		}
		if want := []Column{{Name: "id", Type: "BIGINT"}, {Name: "name", Type: "VARCHAR"}, {Name: "price", Type: "VARCHAR"}}; !reflect.DeepEqual(cols, want) {
			t.Fatalf("columns %v", cols)
		}
		rows, more, err := Sample(ctx, s, from, cols, 2)
		if err != nil {
			return err
		}
		if got := cells(rows); !more || !reflect.DeepEqual(got, [][]string{{"1", "apple", "1,5"}, {"2", "pear", "oops"}}) {
			t.Fatalf("sample %v %v", got, more)
		}
		// A retyped text column: values that don't convert are NULL, and the import doesn't fail.
		plan, err := PlanColumns(cols, []Choice{{Key: "price", Type: null.StringFrom("DOUBLE")}, {Key: "id", Type: null.StringFrom("VARCHAR")}}, true)
		if err != nil {
			return err
		}
		from, _ = Read("csv", filepath.Join(s.Files, "a.csv"), Resolved(1, true, ";"), nil, plan.AsText)
		if _, err := s.Exec(ctx, "CREATE TABLE t AS SELECT "+plan.Select()+" FROM "+from); err != nil {
			return err
		}
		got, _, err := Sample(ctx, s, "t", []Column{{Name: "id", Type: "VARCHAR"}, {Name: "name", Type: "VARCHAR"}, {Name: "price", Type: "DOUBLE"}}, 10)
		if err != nil {
			return err
		}
		if want := [][]string{{"1", "apple", "<null>"}, {"2", "pear", "<null>"}, {"3", "fig", "<null>"}}; !reflect.DeepEqual(cells(got), want) {
			t.Fatalf("retyped %v", cells(got))
		}

		from, _ = Read("jsonl", filepath.Join(s.Files, "b.jsonl"), Text{}, nil, nil)
		cols, err = Describe(ctx, s, "(SELECT n::DOUBLE AS n, tags FROM "+from+")")
		if err != nil {
			return err
		}
		rows, _, err = Sample(ctx, s, "(SELECT n::DOUBLE AS n, tags FROM "+from+")", cols, 10)
		if err != nil {
			return err
		}
		if want := [][]string{{"1.5", "[1,2]"}, {"nan", "<null>"}}; !reflect.DeepEqual(cells(rows), want) {
			t.Fatalf("json %v", cells(rows))
		}
		return nil
	})
}

// A row that doesn't fit the inferred type fails the import, with DuckDB's first line as the message.
func TestBadRowFails(t *testing.T) {
	var body strings.Builder
	body.WriteString("id,v\n")
	for i := range 30000 {
		body.WriteString(strings.Repeat("1", 1+i%3) + ",x\n")
	}
	body.WriteString("oops,x\n")
	session(t, map[string]string{"big.csv": body.String()}, func(ctx context.Context, s *duck.Session) error {
		from, _ := Read("csv", filepath.Join(s.Files, "big.csv"), Text{}, nil, nil)
		_, err := s.Exec(ctx, "CREATE TABLE t AS SELECT * FROM "+from)
		err = SourceError(err, "Import failed: ", func(m string) string { return strings.ReplaceAll(m, "oops", "***") })
		if apperr.KindOf(err) != apperr.KindInvalid || !strings.HasPrefix(err.Error(), "Import failed: ") ||
			strings.Contains(err.Error(), "oops") || strings.Contains(err.Error(), "\n") {
			t.Fatalf("got %v", err)
		}
		if other := errors.New("x"); !errors.Is(SourceError(other, "", nil), other) {
			t.Fatal("other errors pass")
		}
		return nil
	})
}
