package client

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

func TestCheckFlags(t *testing.T) {
	var f checkFlags
	fs := pflag.NewFlagSet("add", pflag.ContinueOnError)
	f.bind(fs)
	if err := fs.Parse([]string{"-c", "a,b", "--min", "0", "--max-age", "2d", "--warn"}); err != nil {
		t.Fatal(err)
	}
	d, err := f.definition(fs, "orders", "UNIQUE")
	if err != nil {
		t.Fatal(err)
	}
	if d.Kind != "unique" || len(d.Columns) != 2 || d.Severity != "warn" || d.GetMinRows() != 0 || d.MinRows == nil ||
		d.MaxRows != nil || d.GetMaxAgeMinutes() != 2*24*60 {
		t.Fatalf("definition %+v", d)
	}
	for in, want := range map[string]int64{"90": 90, "90m": 90, "6H": 360} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "0", "-5m", "2w", "h"} {
		if _, err := parseAge(bad); ExitCode(err) != ExitInvalid {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// Values from the server (sample rows come from imported data) can't drive the terminal.
func TestCheckOutputEscapesControlCharacters(t *testing.T) {
	red := "\x1b[31mred\x1b[0m\u009b\x7f\ttab"
	errMsg := "boom " + red
	checks := []*v1.DataCheck{{
		Id: 1, Description: "d " + red, Definition: &v1.CheckDefinition{Table: "t" + red, Severity: "error"},
		Latest: &v1.CheckResult{Status: "fail", Sample: []string{`{"v":"` + red + `"}`}},
	}, {
		Id: 2, Description: "e", Definition: &v1.CheckDefinition{Table: "t"},
		Latest: &v1.CheckResult{Status: "error", Error: &errMsg},
	}}
	var out bytes.Buffer
	if err := printChecks(&out, checks); err != nil {
		t.Fatal(err)
	}
	if err := printFailures(&out, checks); err != nil {
		t.Fatal(err)
	}
	status := int32(500)
	if err := printWebhook(&out, &v1.CheckWebhook{Url: "https://x/" + red, DeliveredAt: timestamppb.Now(), DeliveryStatus: &status, DeliveryError: &errMsg}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x7f\t") || strings.ContainsRune(got, '\u009b') {
		t.Fatalf("raw control characters in %q", got)
	}
	if !strings.Contains(got, `\x1b[31mred\x1b[0m\x9b\x7f\ttab`) {
		t.Fatalf("not escaped: %q", got)
	}
}

func TestSearchAndCheckOutputEscapeControlCharacters(t *testing.T) {
	red := "\x1b[31mred"
	var out bytes.Buffer
	hits := []*v1.SearchHit{{Kind: v1.SearchHitKind_SEARCH_HIT_KIND_TABLE, Title: "t" + red, Line: 1, Snippet: "SELECT '" + red + "'"}}
	if err := writeSearchHits(&out, hits); err != nil {
		t.Fatal(err)
	}
	line, col := int32(1), int32(2)
	out.WriteString(formatProblem(&v1.QueryProblem{Kind: "Binder", Message: "no column " + red, Line: &line, Column: &col}))
	if got := out.String(); strings.ContainsRune(got, '\x1b') || !strings.Contains(got, `\x1b[31mred`) {
		t.Fatalf("control characters not escaped in %q", got)
	}
}
