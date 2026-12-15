package server

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/IEP/workbench/internal/buildinfo"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/live"
)

// recordingShutdowner remembers the shutdown requests it gets.
type recordingShutdowner struct{ requests int }

func (s *recordingShutdowner) Shutdown(...fx.ShutdownOption) error {
	s.requests++
	return nil
}

// Stopping the app shuts the server down and waits for it; a stop is not a failure.
func TestStartStop(t *testing.T) {
	lc := fxtest.NewLifecycle(t)
	var sd recordingShutdowner
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	Start(lc, &sd, &config.Config{Addr: "127.0.0.1:0"}, ok, live.NewHub(), slog.New(slog.DiscardHandler))
	lc.RequireStart()
	lc.RequireStop()
	if sd.requests != 0 {
		t.Fatalf("a graceful stop asked for %d shutdowns", sd.requests)
	}
}

// failingListener fails on Accept, as a listener whose socket broke would.
type failingListener struct{ net.Listener }

func (failingListener) Accept() (net.Conn, error) { return nil, errors.New("accept: broken") }

// A server that stops serving on its own asks the app to shut down instead of lingering.
func TestServeFailureShutsDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var sd recordingShutdowner
	serve(&http.Server{ReadHeaderTimeout: time.Second}, failingListener{ln}, &sd, slog.New(slog.DiscardHandler))
	if sd.requests != 1 {
		t.Fatalf("shutdown requests: %d, want 1", sd.requests)
	}
}

// Every response carries the server's version and API revision, an error from deeper in the stack included.
func TestBuildHeaders(t *testing.T) {
	denied := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	rec := httptest.NewRecorder()
	buildHeaders(denied).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/x", nil))
	if got := rec.Header().Get(buildinfo.HeaderAPIRevision); got != strconv.Itoa(buildinfo.APIRevision) {
		t.Errorf("revision header = %q, want %d", got, buildinfo.APIRevision)
	}
	if got := rec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.Version() {
		t.Errorf("version header = %q, want %q", got, buildinfo.Version())
	}
}
