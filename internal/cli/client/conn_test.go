package client

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/IEP/workbench/internal/buildinfo"
)

// The client warns, once, only when the server says it speaks an older API revision; a server that sends no
// revision speaks revision 1.
func TestVersionCheck(t *testing.T) {
	tests := []struct {
		name     string
		revision string // the server's header; empty sends none
		warn     bool
	}{
		{name: "same revision", revision: strconv.Itoa(buildinfo.APIRevision)},
		{name: "newer server", revision: strconv.Itoa(buildinfo.APIRevision + 1)},
		{name: "no header", revision: "", warn: buildinfo.APIRevision > 1},
		{name: "older server", revision: strconv.Itoa(buildinfo.APIRevision - 1), warn: true},
		{name: "garbled", revision: "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.revision != "" {
					w.Header().Set(buildinfo.HeaderAPIRevision, tt.revision)
					w.Header().Set(buildinfo.HeaderVersion, "v0.9.0")
				}
			}))
			t.Cleanup(srv.Close)
			var out bytes.Buffer
			hc := &http.Client{Transport: &versionCheck{next: http.DefaultTransport, out: &out}}
			for range 3 {
				res, err := hc.Get(srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
			}
			if n := strings.Count(out.String(), "warning:"); n != map[bool]int{true: 1, false: 0}[tt.warn] {
				t.Fatalf("warnings = %d, want warn=%v: %q", n, tt.warn, out.String())
			}
			if tt.warn && tt.revision != "" && !strings.Contains(out.String(), "v0.9.0") {
				t.Errorf("warning doesn't name the server version: %q", out.String())
			}
		})
	}
}

// Every request names the client's version and API revision.
func TestRequestHeadersCarryBuildInfo(t *testing.T) {
	h := requestHeaders("")
	if h.Get(buildinfo.HeaderAPIRevision) != strconv.Itoa(buildinfo.APIRevision) || h.Get(buildinfo.HeaderVersion) == "" {
		t.Fatalf("headers = %v", h)
	}
}

// Under another name (workbench-client), the examples and the hints name that command, not workbench.
func TestRegisterUnderAnotherName(t *testing.T) {
	t.Cleanup(func() { cmdName = "workbench" })
	root := &cobra.Command{Use: "workbench-client"}
	Register(root)
	run, _, err := root.Find([]string{"query", "run"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(run.Example, "workbench query") || !strings.Contains(run.Example, "| workbench-client query run -") {
		t.Errorf("example not renamed:\n%s", run.Example)
	}
	if got := cmdLine("folders list"); got != "workbench-client folders list" {
		t.Errorf("cmdLine = %q", got)
	}
}
