package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/config"
)

func TestGuard(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	single := NewGuard(&config.Config{Mode: config.ModeSingle, Single: config.Single{AllowedHosts: []string{"wb.local"}}}).Middleware(ok)
	multi := NewGuard(&config.Config{Mode: config.ModeMulti}).Middleware(ok)
	cases := []struct {
		name   string
		h      http.Handler
		method string
		host   string
		origin string
		want   int
	}{
		{"loopback", single, "GET", "127.0.0.1:8080", "", 204},
		{"ipv6 loopback", single, "POST", "[::1]:8080", "http://[::1]:8080", 204},
		{"allowed host", single, "GET", "wb.local:8080", "", 204},
		{"rebound host", single, "GET", "evil.example:8080", "", http.StatusMisdirectedRequest},
		{"foreign origin", multi, "POST", "wb.example.com", "https://evil.example", http.StatusForbidden},
		{"null origin", multi, "POST", "wb.example.com", "null", http.StatusForbidden},
		{"same origin", multi, "POST", "wb.example.com", "https://wb.example.com", 204},
		{"foreign origin, safe method", multi, "GET", "wb.example.com", "https://evil.example", 204},
		{"no origin (CLI)", multi, "POST", "wb.example.com", "", 204},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "/", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: got %d want %d", c.name, w.Code, c.want)
		}
	}
}

func TestLLMsTxt(t *testing.T) {
	for _, mode := range []config.Mode{config.ModeSingle, config.ModeMulti} {
		cfg := &config.Config{Mode: mode}
		r := httptest.NewRequest("GET", "/llms.txt", nil)
		r.Host = "127.0.0.1:8080"
		w := httptest.NewRecorder()
		NewLLMsRoute(cfg, nil).Handler.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, "no MCP endpoint") ||
			!strings.Contains(body, "export WORKBENCH_URL=http://127.0.0.1:8080") {
			t.Fatalf("%s: %d\n%s", mode, w.Code, body)
		}
		if strings.Contains(body, "WORKBENCH_TOKEN") != (mode == config.ModeMulti) {
			t.Errorf("%s: token instructions only in multi-user mode", mode)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/mcp", nil)
	r.Host = "wb.example.com"
	NewNoMCPRoute(&config.Config{}).Handler.ServeHTTP(w, r)
	if w.Code != 404 || !strings.Contains(w.Body.String(), "http://wb.example.com/llms.txt") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestUIFallback(t *testing.T) {
	h, err := ui(nil)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/assets/missing.js": 404, "/favicon-missing.png": 404} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
}
