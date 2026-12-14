package tabular

import (
	"reflect"
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
)

func TestDetectDelimiter(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"semicolon with decimal commas", []string{"id;name;price", "1;apple;1,5", "2;pear;2"}, ";"},
		{"comma", []string{"a,b,c", "1,2,3"}, ","},
		{"tab", []string{"a\tb", "1\t2"}, "\t"},
		{"pipe", []string{"a|b|c", "1|2|3", "4|5|6"}, "|"},
		{"quoted commas don't count", []string{`a;b`, `"x,y,z";2`, `"p,q";3`}, ";"},
		{"nothing: comma", []string{"one", "two"}, ","},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectDelimiter(tc.lines); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectSkip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		d     rune
		want  int
	}{
		{"title lines", []string{"Exported from ERP", "Period: Q1", "id;name;price", "1;apple;1,5", "2;pear;2"}, ';', 2},
		{"no title", []string{"a,b", "1,2", "3,4"}, ',', 0},
		{"blank line above", []string{"Report", "", "a,b,c", "1,2,3"}, ',', 2},
		{"single column", []string{"a", "1"}, ',', 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectSkip(tc.lines, tc.d); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLines(t *testing.T) {
	if got := Lines("a\r\nb\nc\n\n"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("got %q", got)
	}
}

func TestText(t *testing.T) {
	var unset Text
	if unset.Skip() != 0 || !unset.Header() {
		t.Fatal("defaults: skip 0, with header")
	}
	if (Text{SkipRows: null.IntFrom(-3)}).Skip() != 0 {
		t.Fatal("negative skip counts as 0")
	}
	if err := RequireDelimiter(";;"); err == nil || err.Error() != "The delimiter must be one character" {
		t.Fatalf("got %v", err)
	}
	if err := RequireDelimiter("é"); err != nil {
		t.Fatal(err)
	}
}

func TestPlanColumns(t *testing.T) {
	src := []Column{{Name: "id", Type: "BIGINT"}, {Name: "name", Type: "VARCHAR"}, {Name: "price", Type: "VARCHAR"}}
	for _, tc := range []struct {
		name    string
		choices []Choice
		text    bool
		exprs   []string
		retyped []string
		asText  []string
		err     string
	}{
		{name: "as inferred", exprs: []string{`"id" AS "id"`, `"name" AS "name"`, `"price" AS "price"`}},
		{
			name: "rename, retype, drop", choices: []Choice{
				{Key: "name", Name: null.StringFrom(" label ")},
				{Key: "price", Type: null.StringFrom("double")},
				{Key: "id", Include: null.BoolFrom(false)},
			},
			exprs: []string{`"name" AS "label"`, `TRY_CAST("price" AS DOUBLE) AS "price"`}, retyped: []string{"price"},
		},
		{
			name: "dropped text columns are read as text", text: true, choices: []Choice{{Key: "id", Include: null.BoolFrom(false)}},
			exprs: []string{`"name" AS "name"`, `"price" AS "price"`}, asText: []string{"id"},
		},
		{
			name: "to text is a read as text", text: true, choices: []Choice{{Key: "id", Type: null.StringFrom("varchar")}},
			exprs: []string{`"id" AS "id"`, `"name" AS "name"`, `"price" AS "price"`}, asText: []string{"id"},
		},
		{
			name: "a decimal's precision", choices: []Choice{{Key: "price", Type: null.StringFrom("decimal(10, 2)")}},
			exprs: []string{`"id" AS "id"`, `"name" AS "name"`, `TRY_CAST("price" AS DECIMAL(10,2)) AS "price"`}, retyped: []string{"price"},
		},
		{
			name: "retyped text", text: true, choices: []Choice{{Key: "id", Type: null.StringFrom("DECIMAL(38, 10)")}},
			exprs: []string{
				`CASE WHEN "id" IS NULL THEN NULL ELSE TRY_CAST(concat("id", '') AS DECIMAL(38,10)) END AS "id"`,
				`"name" AS "name"`, `"price" AS "price"`,
			},
			retyped: []string{"id"}, asText: []string{"id"},
		},
		{
			name: "same type is no change", choices: []Choice{{Key: "id", Type: null.StringFrom("bigint")}},
			exprs: []string{`"id" AS "id"`, `"name" AS "name"`, `"price" AS "price"`},
		},
		{name: "duplicate", choices: []Choice{{Key: "name", Name: null.StringFrom("ID")}}, err: "Duplicate column name 'ID'"},
		{name: "unsupported type", choices: []Choice{{Key: "id", Type: null.StringFrom("UInt8")}}, err: "Unsupported column type 'UInt8'"},
		{name: "no SQL through the type", choices: []Choice{{Key: "id", Type: null.StringFrom("INT) AS x, (SELECT 1")}}, err: "Unsupported column type"},
		{name: "nothing left", choices: []Choice{
			{Key: "id", Include: null.BoolFrom(false)}, {Key: "name", Include: null.BoolFrom(false)}, {Key: "price", Include: null.BoolFrom(false)},
		}, err: "No columns selected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := PlanColumns(src, tc.choices, tc.text)
			if tc.err != "" {
				if apperr.KindOf(err) != apperr.KindInvalid || !strings.HasPrefix(err.Error(), tc.err) {
					t.Fatalf("got %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(p.Exprs, tc.exprs) || !reflect.DeepEqual(p.Converted, tc.retyped) || !reflect.DeepEqual(p.AsText, tc.asText) {
				t.Fatalf("got %#v", p)
			}
		})
	}
}

func TestRead(t *testing.T) {
	for _, tc := range []struct {
		name, format string
		text         Text
		detected     []Column
		asText       []string
		want, err    string
	}{
		{name: "csv detected", format: "csv", want: "read_csv('/f/a''s.csv', auto_detect = true, header = true)"},
		{
			name: "csv options", format: "csv", text: Resolved(2, false, ";"), asText: []string{`a"b`},
			want: `read_csv('/f/a''s.csv', auto_detect = true, header = false, delim = ';', skip = 2, types = {'a"b': 'VARCHAR'})`,
		},
		{name: "tsv", format: "tsv", text: Resolved(0, true, ","), want: "read_csv('/f/a''s.csv', auto_detect = true, header = true, delim = '\t', skip = 0)"},
		{name: "jsonl", format: "jsonl", want: "read_json('/f/a''s.csv', format = 'newline_delimited')"},
		{name: "parquet", format: "parquet", want: "read_parquet('/f/a''s.csv')"},
		{
			name: "csv whole file", format: "csv", text: Text{TypeDetection: null.StringFrom("FULL")},
			want: "read_csv('/f/a''s.csv', auto_detect = true, header = true, sample_size = -1)",
		},
		{
			name: "jsonl as text", format: "jsonl", text: Text{TypeDetection: null.StringFrom("full")},
			detected: []Column{{Name: "id", Type: "BIGINT"}, {Name: "o", Type: "STRUCT(k BIGINT)"}, {Name: "x", Type: "VARCHAR", Detected: "DATE"}},
			asText:   []string{"o"},
			want:     "read_json('/f/a''s.csv', format = 'newline_delimited', sample_size = -1, columns = {'id': 'BIGINT', 'o': 'VARCHAR', 'x': 'DATE'})",
		},
		{name: "jsonl as text needs the columns", format: "jsonl", asText: []string{"o"}, err: "reading JSON columns as text needs the detected columns"},
		{name: "detection", format: "csv", text: Text{TypeDetection: null.StringFrom("guess")}, err: "Type detection must be sample, full or none"},
		{name: "delimiter", format: "csv", text: Text{Delimiter: null.StringFrom("';")}, err: "The delimiter must be one character"},
		{name: "format", format: "xml", err: "Unsupported format 'xml'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Read(tc.format, "/f/a's.csv", tc.text, tc.detected, tc.asText)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("got %v", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %s, %v\nwant %s", got, err, tc.want)
			}
		})
	}
}

func TestParseRow(t *testing.T) {
	row, err := ParseRow("[\"a\\\"b\", 12345678901234567890, null, 1.50, true, [1, 2], {\"k\": \"v\"}]")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range row {
		got = append(got, c.ValueOr("<null>"))
	}
	want := []string{`a"b`, "12345678901234567890", "<null>", "1.50", "true", "[1,2]", `{"k":"v"}`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	if _, err := ParseRow("not json"); err == nil || !strings.Contains(err.Error(), "preview row") {
		t.Fatalf("got %v", err)
	}
}
