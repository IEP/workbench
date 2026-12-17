package client

import (
	"testing"

	"github.com/spf13/pflag"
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
