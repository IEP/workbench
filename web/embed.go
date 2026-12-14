// Package web holds the built web UI (dist/, produced by `bun run build`), embedded into the server.
package web

import "embed"

// Dist is the built UI. Before the first UI build it holds only a placeholder, and the server says so.
//
//go:embed all:dist
var Dist embed.FS
