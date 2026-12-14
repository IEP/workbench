package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/IEP/workbench/internal/config"
)

// Guard protects a server that the user's own browser can reach from other websites.
//
//   - CSRF (all modes): a state-changing request carrying an Origin other than this server's own is
//     refused. Browsers always send Origin on cross-site POST/PUT/PATCH/DELETE (including "simple"
//     form posts that skip CORS preflight); non-browser clients (curl, the CLI) send none.
//   - DNS rebinding (single-user mode): with no login, the only thing that makes a request "ours" is
//     that it targets a loopback name. A rebound attacker domain arrives with its own name in Host,
//     so only loopback hosts (plus single.allowed_hosts) are answered.
type Guard struct {
	cfg *config.Config
}

// NewGuard builds the guard for cfg's mode (and, in single-user mode, its allowed hosts).
func NewGuard(cfg *config.Config) *Guard { return &Guard{cfg: cfg} }

// Middleware refuses what the guard protects against before next sees it, with a JSON error: a
// disallowed Host with 421, a cross-origin state-changing request with 403.
func (g *Guard) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.cfg.Mode == config.ModeSingle && !g.hostAllowed(r.Host) {
			reject(w, http.StatusMisdirectedRequest, "Host not allowed for a single-user workbench: "+r.Host)
			return
		}
		origin := r.Header.Get("Origin")
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		if origin != "" && !safe && !sameOrigin(origin, r.Host) {
			reject(w, http.StatusForbidden, "Cross-origin request rejected")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *Guard) hostAllowed(host string) bool {
	if host == "" {
		return false
	}
	name := hostName(host)
	if isLoopback(name) {
		return true
	}
	for _, h := range g.cfg.Single.AllowedHosts {
		if strings.EqualFold(h, name) {
			return true
		}
	}
	return false
}

// isLoopback reports whether a host name without its port names this machine's loopback address.
func isLoopback(name string) bool {
	switch name {
	case "localhost", "127.0.0.1", "[::1]", "::1":
		return true
	}
	return false
}

// sameOrigin compares an Origin header with the Host the request was sent to.
func sameOrigin(origin, host string) bool {
	if host == "" || origin == "null" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// hostName drops the port: "127.0.0.1:8080" → "127.0.0.1", "[::1]:8080" → "[::1]".
func hostName(host string) string {
	h := strings.ToLower(host)
	if strings.HasPrefix(h, "[") {
		if i := strings.Index(h, "]"); i > 0 {
			return h[:i+1]
		}
		return h
	}
	if i := strings.LastIndex(h, ":"); i >= 0 {
		return h[:i]
	}
	return h
}

func reject(w http.ResponseWriter, status int, message string) {
	writeJSONError(w, status, message, "")
}
