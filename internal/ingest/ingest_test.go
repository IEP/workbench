package ingest

import (
	"bytes"
	"encoding/json"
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
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/tabular"
)

func TestSuggestTableName(t *testing.T) {
	for in, want := range map[string]string{
		"Sales Q1 2024.xlsx":             "sales_q1_2024",
		"2024 report.csv":                "t_2024_report",
		"__weird--name__.tsv":            "weird_name",
		"":                               "data",
		"???.csv":                        "data",
		"Ümlaut Städte.csv":              "mlaut_st_dte",
		"archive.tar.gz":                 "archive_tar",
		strings.Repeat("a", 80) + ".csv": strings.Repeat("a", 63),
	} {
		if got := SuggestTableName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestDetectFormat(t *testing.T) {
	for _, tc := range []struct {
		head []byte
		name string
		want Format
	}{
		{[]byte("PAR1"), "x.csv", Parquet},
		{[]byte("PK\x03\x04"), "x.csv", XLSX},
		{[]byte{0xD0, 0xCF, 0x11, 0xE0}, "old.xls", XLSX},
		{[]byte("a\tb\n"), "X.TSV", TSV},
		{[]byte("a\tb\n"), "x.tab", TSV},
		{[]byte(`{"a"`), "x.ndjson", JSONL},
		{[]byte(`{"a"`), "x.json", JSONL},
		{[]byte("a,b\n"), "export", CSV},
		{[]byte("a"), "short.csv", CSV},
	} {
		path := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(path, tc.head, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := DetectFormat(path, tc.name)
		if err != nil || got != tc.want {
			t.Errorf("%q %s: got %s, %v; want %s", tc.head, tc.name, got, err, tc.want)
		}
	}
}

func TestParseFormat(t *testing.T) {
	if f, err := ParseFormat(" JSONL "); err != nil || f != JSONL {
		t.Fatal(f, err)
	}
	if f, err := ParseFormat(""); err != nil || f != "" {
		t.Fatal(f, err)
	}
	if _, err := ParseFormat("xml"); apperr.KindOf(err) != apperr.KindInvalid {
		t.Fatal(err)
	}
}

func TestOptionsJSON(t *testing.T) {
	o := Options{
		Sheet: null.IntFrom(1), Range: null.StringFrom("A3:D7"), SkipRowsStartingWith: []string{},
		SkipRows: null.IntFrom(2), Delimiter: null.StringFrom(";"),
	}
	b := o.marshal()
	if !bytes.Contains(b, []byte(`"skipRows":2`)) || !bytes.Contains(b, []byte(`"skipRowsStartingWith":[]`)) ||
		!bytes.Contains(b, []byte(`"hasHeader":null`)) {
		t.Fatalf("%s", b)
	}
	if back := storedOptions(b); !reflect.DeepEqual(back, o) {
		t.Fatalf("got %+v", back)
	}
	if back := storedOptions([]byte("{}")); !reflect.DeepEqual(back, Options{}) || back.SkipRowsStartingWith != nil {
		t.Fatalf("got %+v", back)
	}
	text := o.Text()
	if text.Skip() != 2 || !text.Header() || o.WithText(tabular.Resolved(0, false, ",")).Delimiter.String != "," {
		t.Fatal("text options")
	}
}

func newStaging(t *testing.T) *Staging {
	t.Helper()
	cfg := &config.Config{DataDir: t.TempDir(), Imports: config.Imports{DraftTTL: time.Hour}}
	return NewStaging(cfg, duck.New(cfg, slog.New(slog.DiscardHandler)))
}

func TestStaging(t *testing.T) {
	s := newStaging(t)
	st, err := s.Write(1, strings.NewReader("a,b\n1,2\n"), 8)
	if err != nil || st.Size != 8 {
		t.Fatal(st, err)
	}
	st, err = s.Settle(st, CSV)
	if err != nil || st.Path != filepath.Join(s.Dir(1), st.ID+".csv") {
		t.Fatal(st, err)
	}
	d := entities.ImportDraft{ID: st.ID, WorkspaceID: 1, StagedPath: null.StringFrom(st.Path)}
	if p, err := s.Path(d); err != nil || p != st.Path {
		t.Fatal(p, err)
	}
	if err := s.Delete(d); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path); !os.IsNotExist(err) {
		t.Fatal("staged file kept")
	}

	_, err = s.Write(1, strings.NewReader("123456789"), 8)
	if apperr.KindOf(err) != apperr.KindTooLarge {
		t.Fatalf("got %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.Dir(1), "*")); len(left) != 0 {
		t.Fatalf("partial upload kept: %v", left)
	}

	dir := s.Dir(1)
	for _, p := range []string{
		dir + "-evil/x.csv", filepath.Join(dir, "..", "x.csv"), dir, "relative.csv",
		filepath.Join(dir, "sub", "x.csv"), filepath.Join(s.Dir(2), "x.csv"),
	} {
		if _, err := s.Path(entities.ImportDraft{WorkspaceID: 1, StagedPath: null.StringFrom(p)}); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
	if err := s.Delete(entities.ImportDraft{}); err != nil {
		t.Fatal("remote drafts have no file")
	}
}

func TestNewID(t *testing.T) {
	id := newID()
	if len(id) != 36 || id[14] != '4' || id == newID() {
		t.Fatal(id)
	}
}

func TestResolveText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.csv")
	if err := os.WriteFile(path, []byte("Exported from ERP\nPeriod: Q1\nid;name;price\n1;apple;1,5\n2;pear;2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts, notes, err := resolveText(path, CSV, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Delimiter.String != ";" || opts.SkipRows.Int64 != 2 || !opts.HasHeader.Bool {
		t.Fatalf("got %+v", opts)
	}
	if !reflect.DeepEqual(notes, []string{"Skipped 2 lines above the header"}) {
		t.Fatalf("got %q", notes)
	}
	// Given values win, and nothing is noted.
	opts, notes, err = resolveText(path, CSV, Options{SkipRows: null.IntFrom(0), Delimiter: null.StringFrom(","), HasHeader: null.BoolFrom(false)})
	if err != nil || opts.Delimiter.String != "," || opts.SkipRows.Int64 != 0 || opts.HasHeader.Bool || notes != nil {
		t.Fatalf("got %+v %q %v", opts, notes, err)
	}
	if _, _, err := resolveText(path, CSV, Options{Delimiter: null.StringFrom("ab")}); err == nil {
		t.Fatal("long delimiter accepted")
	}
	// TSV always splits on tabs; JSON lines are left alone.
	if opts, _, _ := resolveText(path, TSV, Options{Delimiter: null.StringFrom(";")}); opts.Delimiter.String != "\t" {
		t.Fatalf("got %+v", opts)
	}
	if opts, _, _ := resolveText(path, JSONL, Options{}); !reflect.DeepEqual(opts, Options{}) {
		t.Fatalf("got %+v", opts)
	}
}

func TestFirstLinesDropsCutLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.csv")
	if err := os.WriteFile(path, []byte("a,b\r\n1,2\r\n3,"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, err := firstLines(path, 60)
	if err != nil || !reflect.DeepEqual(lines, []string{"a,b", "1,2"}) {
		t.Fatalf("got %q %v", lines, err)
	}
}

func TestKindOf(t *testing.T) {
	src, _ := json.Marshal(map[string]any{"kind": "s3"})
	if kindOf(entities.ImportDraft{}) != "file" || kindOf(entities.ImportDraft{Source: src}) != "s3" {
		t.Fatal("kind")
	}
}
