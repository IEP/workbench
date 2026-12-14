package tabular

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/duck"
)

func TestParseSchema(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     Schema
		err      string
	}{
		{name: "blank", in: "  "},
		{
			name: "list", in: "id int, name string, joined date, notes, score AUTO",
			want: Schema{{"id", "BIGINT"}, {"name", "VARCHAR"}, {"joined", "DATE"}, {"notes", ""}, {"score", ""}},
		},
		{
			name: "lines and colons", in: "id: INT64\n\"order date\": DATETIME\n[unit price] float64\n`ok` bool",
			want: Schema{{"id", "BIGINT"}, {"order date", "TIMESTAMP"}, {"unit price", "DOUBLE"}, {"ok", "BOOLEAN"}},
		},
		{
			name: "create table",
			in: `CREATE TABLE public.orders (
				id INTEGER NOT NULL PRIMARY KEY,
				amount NUMERIC(10, 2) DEFAULT 0,
				placed_at timestamp with time zone,
				note character varying(200),
				CONSTRAINT pk PRIMARY KEY (id)
			);`,
			want: Schema{{"id", "BIGINT"}, {"amount", "DECIMAL(10,2)"}, {"placed_at", "TIMESTAMP"}, {"note", "VARCHAR"}},
		},
		{
			name: "dialects", in: "a Nullable(Int32), b datetime64[ns], c StringType, d DecimalType(12,4), e NUMBER(5), f Int?, g double precision, h number",
			want: Schema{{"a", "BIGINT"}, {"b", "TIMESTAMP"}, {"c", "VARCHAR"}, {"d", "DECIMAL(12,4)"}, {"e", "DECIMAL(5,0)"}, {"f", "BIGINT"}, {"g", "DOUBLE"}, {"h", "DOUBLE"}},
		},
		{
			name: "json object, in order", in: `{"z": "integer", "a": "string", "m": null}`,
			want: Schema{{"z", "BIGINT"}, {"a", "VARCHAR"}, {"m", ""}},
		},
		{
			name: "json fields", in: `{"fields": [{"name": "id", "type": "INT64", "mode": "REQUIRED"}, {"name": "ts", "type": "TIMESTAMP"}]}`,
			want: Schema{{"id", "BIGINT"}, {"ts", "TIMESTAMP"}},
		},
		{
			name: "json list", in: `[{"name": "id", "type": "integer"}, {"name": "any"}]`,
			want: Schema{{"id", "BIGINT"}, {"any", ""}},
		},
		{
			name: "json schema",
			in:   `{"type": "object", "properties": {"when": {"type": "string", "format": "date-time"}, "n": {"type": ["null", "number"]}, "s": {"type": "string"}}}`,
			want: Schema{{"when", "TIMESTAMP"}, {"n", "DOUBLE"}, {"s", "VARCHAR"}},
		},
		{name: "unknown type", in: "id blob", err: "Unknown type 'blob' for column 'id'"},
		{name: "a list isn't its element", in: "ids BIGINT[]", err: "Unknown type 'BIGINT[]'"},
		{name: "doubled quotes", in: `"say ""hi""" string, ` + "`a``b` int", want: Schema{{`say "hi"`, "VARCHAR"}, {"a`b", "BIGINT"}}},
		{name: "no SQL through the type", in: "id INT) AS x, (SELECT 1", err: "Unknown type"},
		{name: "decimal out of range", in: "id decimal(99,2)", err: "Unknown type 'decimal(99,2)'"},
		{name: "duplicate", in: "a int, A string", err: "Column 'A' appears twice in the schema"},
		{name: "bad json", in: `{"a": `, err: "The schema isn't valid JSON"},
		{name: "unclosed quote", in: `"a int`, err: "Unclosed quote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSchema(tc.in)
			if tc.err != "" {
				if apperr.KindOf(err) != apperr.KindInvalid || !strings.HasPrefix(err.Error(), tc.err) {
					t.Fatalf("got %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, %v", got, err)
			}
		})
	}
}

func TestSchemaApply(t *testing.T) {
	cols := []Column{{Name: "id", Type: "BIGINT"}, {Name: "Name", Type: "VARCHAR"}}
	got, err := Schema{{"name", "DATE"}, {"id", ""}}.Apply(cols)
	want := []Column{{Name: "id", Type: "BIGINT"}, {Name: "Name", Type: "DATE", Detected: "VARCHAR", Declared: true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := (Schema{{"nope", "DATE"}}).Apply(cols); err == nil || err.Error() != "Column 'nope' in the schema isn't in the source (its columns: id, Name)" {
		t.Fatalf("got %v", err)
	}
}

// Declared types, AUTO, detection none and excluded columns, read by DuckDB end to end.
func TestSchemaImports(t *testing.T) {
	var big strings.Builder
	big.WriteString("id,flag,junk\n")
	for i := range 30000 {
		big.WriteString("1,true,5\n")
		_ = i
	}
	big.WriteString("2,maybe,oops\n")
	files := map[string]string{
		"a.csv":   "id,joined,amount,notes\n1,01/02/2024,1.5,x\n2,02/03/2024,n/a,y\n",
		"big.csv": big.String(),
		"b.jsonl": "{\"id\": 1, \"d\": \"2024-01-02\", \"o\": {\"k\": 1}}\n{\"id\": 2, \"d\": \"bad\", \"o\": null}\n",
	}
	session(t, files, func(ctx context.Context, s *duck.Session) error {
		load := func(format, file string, text Text, choices []Choice) ([]Column, [][]string, error) {
			read := func(text Text, detected []Column, asText []string) (string, error) {
				return Read(format, filepath.Join(s.Files, file), text, detected, asText)
			}
			cols, err := Infer(ctx, s, read, text, true)
			if err != nil {
				return nil, nil, err
			}
			plan, err := PlanColumns(cols, choices, true)
			if err != nil {
				return nil, nil, err
			}
			q, err := plan.Query(read, text, cols)
			if err != nil {
				return nil, nil, err
			}
			if _, err := s.Exec(ctx, "CREATE OR REPLACE TABLE t AS "+q); err != nil {
				return nil, nil, err
			}
			out, err := Describe(ctx, s, "t")
			if err != nil {
				return nil, nil, err
			}
			rows, _, err := Sample(ctx, s, "t", out, 10)
			return out, cells(rows), err
		}

		// Declared types convert; AUTO and unlisted columns keep the detected type.
		_, _, err := load("csv", "a.csv", Text{Schema: null.StringFrom("id string, joined auto, amount decimal(10,2)")}, nil)
		if err == nil || !strings.Contains(err.Error(), "Column 'amount': the value 'n/a' isn't a valid DECIMAL(10,2) (the type the schema declares)") {
			t.Fatalf("a value that doesn't fit a declared type should fail: %v", err)
		}
		// The same column with its type chosen per column: the misfit is NULL.
		cols, rows, err := load("csv", "a.csv", Text{Schema: null.StringFrom("id string, joined auto")},
			[]Choice{{Key: "amount", Type: null.StringFrom("DECIMAL(10,2)")}})
		if err != nil {
			return err
		}
		if want := []Column{{Name: "id", Type: "VARCHAR"}, {Name: "joined", Type: "DATE"}, {Name: "amount", Type: "DECIMAL(10,2)"}, {Name: "notes", Type: "VARCHAR"}}; !reflect.DeepEqual(cols, want) {
			t.Fatalf("columns %v", cols)
		}
		if want := [][]string{{"1", "2024-02-01", "1.5", "x"}, {"2", "2024-03-02", "<null>", "y"}}; !reflect.DeepEqual(rows, want) {
			t.Fatalf("rows %v", rows)
		}

		// Detection none: all text, except what the schema declares (AUTO is detected).
		cols, _, err = load("csv", "a.csv", Text{TypeDetection: null.StringFrom("none"), Schema: null.StringFrom("id AUTO")}, nil)
		if err != nil {
			return err
		}
		if want := []Column{{Name: "id", Type: "BIGINT"}, {Name: "joined", Type: "VARCHAR"}, {Name: "amount", Type: "VARCHAR"}, {Name: "notes", Type: "VARCHAR"}}; !reflect.DeepEqual(cols, want) {
			t.Fatalf("none %v", cols)
		}

		// A bad value past the sample fails a detected column, but not an excluded one…
		if _, _, err := load("csv", "big.csv", Text{}, []Choice{{Key: "flag", Include: null.BoolFrom(false)}}); err == nil {
			t.Fatal("junk past the sample should fail the import")
		}
		cols, _, err = load("csv", "big.csv", Text{}, []Choice{{Key: "flag", Include: null.BoolFrom(false)}, {Key: "junk", Include: null.BoolFrom(false)}})
		if err != nil || len(cols) != 1 {
			t.Fatalf("excluded columns failed the import: %v %v", cols, err)
		}
		// …and detecting over the whole file finds the right types.
		cols, _, err = load("csv", "big.csv", Text{TypeDetection: null.StringFrom("full")}, nil)
		if want := []Column{{Name: "id", Type: "BIGINT"}, {Name: "flag", Type: "VARCHAR"}, {Name: "junk", Type: "VARCHAR"}}; err != nil || !reflect.DeepEqual(cols, want) {
			t.Fatalf("full %v %v", cols, err)
		}

		// JSON lines: declared types are checked, excluded nested columns are skipped.
		if _, _, err = load("jsonl", "b.jsonl", Text{Schema: null.StringFrom(`{"d": "date"}`)}, nil); err == nil ||
			!strings.Contains(err.Error(), "Column 'd': the value 'bad' isn't a valid DATE") {
			t.Fatalf("json misfit: %v", err)
		}
		cols, rows, err = load("jsonl", "b.jsonl", Text{Schema: null.StringFrom(`{"id": "string"}`)}, []Choice{{Key: "o", Include: null.BoolFrom(false)}})
		if err != nil {
			return err
		}
		if want := []Column{{Name: "id", Type: "VARCHAR"}, {Name: "d", Type: "VARCHAR"}}; !reflect.DeepEqual(cols, want) {
			t.Fatalf("json columns %v", cols)
		}
		if want := [][]string{{"1", "2024-01-02"}, {"2", "bad"}}; !reflect.DeepEqual(rows, want) {
			t.Fatalf("json rows %v", rows)
		}
		return nil
	})
}
