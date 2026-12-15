// Package server is the HTTP server: Connect services, the few plain-HTTP endpoints (uploads, the
// sign-in redirect), and the embedded web UI.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/buildinfo"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/live"
	"github.com/IEP/workbench/internal/server/rpc"
)

// Route is a plain-HTTP endpoint, registered with AsRoute. Pattern is a net/http ServeMux pattern
// ("POST /api/workspaces/{ws}/uploads").
type Route struct {
	Pattern string
	Handler http.Handler
}

// AsRoute registers a constructor returning a Route.
func AsRoute(constructor any) any {
	return fx.Annotate(constructor, fx.ResultTags(`group:"routes"`))
}

// handlerParams are the endpoints NewHandler mounts and the middleware around them.
type handlerParams struct {
	fx.In
	Log      *slog.Logger
	Identity *auth.Identity
	Guard    *Guard
	Hub      *live.Hub
	Services []rpc.Service `group:"rpc"`
	Routes   []Route       `group:"routes"`
}

// NewHandler assembles every endpoint behind the request guard and the identity middleware.
func NewHandler(p handlerParams) (http.Handler, error) {
	mux := http.NewServeMux()
	opts := []connect.HandlerOption{connect.WithInterceptors(rpc.ErrorInterceptor(p.Log), rpc.ChangeInterceptor(p.Hub))}
	for _, s := range p.Services {
		pattern, h := s.Mount(opts...)
		mux.Handle(pattern, h)
	}
	for _, r := range p.Routes {
		mux.Handle(r.Pattern, r.Handler)
	}
	// Anything else under /api, and discovery probes under /.well-known, must get a 404, not the UI.
	notFound := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSONError(w, http.StatusNotFound, "Not found", "")
	})
	mux.Handle("/api/", notFound)
	mux.Handle("/.well-known/", notFound)
	app, err := ui(p.Log)
	if err != nil {
		return nil, err
	}
	mux.Handle("/", app)
	return buildHeaders(p.Guard.Middleware(p.Identity.Middleware(mux))), nil
}

// buildHeaders puts the server's version and API revision on every response, rejections by the guard included, so
// a client can tell when it is newer than the server it talks to.
func buildHeaders(next http.Handler) http.Handler {
	version, revision := buildinfo.Version(), strconv.Itoa(buildinfo.APIRevision)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(buildinfo.HeaderVersion, version)
		w.Header().Set(buildinfo.HeaderAPIRevision, revision)
		next.ServeHTTP(w, r)
	})
}

func writeJSONError(w http.ResponseWriter, status int, message, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]string{"error": message}
	if code != "" {
		body["code"] = code
	}
	_ = json.NewEncoder(w).Encode(body)
}

// WriteError answers a plain-HTTP request with a service error as {"error", "code"} and its status.
func WriteError(w http.ResponseWriter, err error, log *slog.Logger) {
	status, msg, code := rpc.HTTPStatus(err, log)
	writeJSONError(w, status, msg, code)
}

// Start listens on the configured address for the app's lifetime. Stopping the app shuts the server
// down gracefully and waits for it; if the server stops serving on its own, Start asks fx to shut the
// app down with exit code 1 rather than leave a process without a listener.
func Start(lc fx.Lifecycle, shutdowner fx.Shutdowner, cfg *config.Config, handler http.Handler, hub *live.Hub, log *slog.Logger) {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // gRPC and HTTP/2 clients without TLS
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: 10 * time.Second,
		// No write timeout: query results and exports stream for as long as they take.
	}
	// Watch streams never go idle on their own: ending them lets Shutdown finish.
	srv.RegisterOnShutdown(hub.Close)
	served := make(chan struct{}) // closed when Serve has returned
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			ln, err := net.Listen("tcp", cfg.Addr)
			if err != nil {
				return err
			}
			log.Info("workbench listening", "addr", "http://"+ln.Addr().String(), "mode", cfg.Mode)
			go func() {
				defer close(served)
				serve(srv, ln, shutdowner, log)
			}()
			return nil
		},
		OnStop: func(ctx context.Context) error {
			err := srv.Shutdown(ctx)
			select {
			case <-served:
			case <-ctx.Done():
				if err == nil {
					err = ctx.Err()
				}
			}
			return err
		},
	})
}

// serve runs srv on ln until it is shut down. Any other end is unexpected: it is logged, and the app is
// asked to shut down with exit code 1.
func serve(srv *http.Server, ln net.Listener, shutdowner fx.Shutdowner, log *slog.Logger) {
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return
	}
	log.Error("server stopped", "err", err)
	if err := shutdowner.Shutdown(fx.ExitCode(1)); err != nil {
		log.Error("shut down after the server stopped", "err", err)
	}
}
