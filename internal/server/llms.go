package server

import (
	"bytes"
	_ "embed"
	"log/slog"
	"net/http"
	"strings"
	"text/template"

	"github.com/IEP/workbench/internal/config"
)

//go:embed llms.txt.tmpl
var llmsText string

var llmsTemplate = template.Must(template.New("llms.txt").Parse(llmsText))

// NewLLMsRoute serves /llms.txt: what an agent pointed at this server needs to know, chiefly that it
// talks to the workbench through the CLI. It names this server's own URL and mode, so its commands work
// as written.
func NewLLMsRoute(cfg *config.Config, log *slog.Logger) Route {
	return Route{Pattern: "GET /llms.txt", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var out bytes.Buffer
		err := llmsTemplate.Execute(&out, map[string]any{
			"BaseURL": baseURL(r, cfg),
			"Mode":    string(cfg.Mode),
			"Multi":   cfg.Mode == config.ModeMulti,
		})
		if err != nil {
			log.Error("render llms.txt", "err", err)
			http.Error(w, "Internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(out.Bytes())
	})}
}

// NewNoMCPRoute answers MCP clients probing /mcp: there is no MCP endpoint, and /llms.txt says what to
// use instead.
func NewNoMCPRoute(cfg *config.Config) Route {
	return Route{Pattern: "/mcp", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, http.StatusNotFound,
			"This workbench has no MCP endpoint. Use the workbench CLI: see "+baseURL(r, cfg)+"/llms.txt", "")
	})}
}

// baseURL is how the client reached this server.
func baseURL(r *http.Request, cfg *config.Config) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") || cfg.Multi.SecureCookie {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
