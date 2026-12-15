package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"

	"connectrpc.com/connect"

	"github.com/IEP/workbench/internal/buildinfo"
)

// viaHeader tells the server a request comes from the CLI, so each CLI edit to a notebook cell is
// kept as its own revision in the history.
const viaHeader = "X-Workbench-Via"

func requestHeaders(token string) http.Header {
	h := http.Header{}
	h.Set(viaHeader, "cli")
	h.Set(buildinfo.HeaderVersion, buildinfo.Version())
	h.Set(buildinfo.HeaderAPIRevision, strconv.Itoa(buildinfo.APIRevision))
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	return h
}

func connectOptions(h http.Header) []connect.ClientOption {
	return []connect.ClientOption{connect.WithInterceptors(headerInterceptor{h})}
}

// headerInterceptor adds fixed headers to unary and streaming calls alike.
type headerInterceptor struct{ h http.Header }

func (i headerInterceptor) set(dst http.Header) {
	for k, vs := range i.h {
		dst[k] = append([]string(nil), vs...)
	}
}

func (i headerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		i.set(req.Header())
		return next(ctx, req)
	}
}

func (i headerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		i.set(conn.RequestHeader())
		return conn
	}
}

func (i headerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// versionCheck warns, once per command, when the server speaks an older API revision than this client: it may
// then ignore options the client sends, and still answer as if it had applied them. A server that sends no
// revision predates the header and speaks revision 1. Every response goes through here, RPCs and uploads alike.
type versionCheck struct {
	next http.RoundTripper
	out  io.Writer
	once sync.Once
}

func (v *versionCheck) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := v.next.RoundTrip(req)
	if err == nil && v.out != nil {
		v.once.Do(func() { v.check(res.Header) })
	}
	return res, err
}

func (v *versionCheck) check(h http.Header) {
	revision := 1
	if s := h.Get(buildinfo.HeaderAPIRevision); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			return
		}
		revision = n
	}
	if revision >= buildinfo.APIRevision {
		return
	}
	server := h.Get(buildinfo.HeaderVersion)
	if server == "" {
		server = "an older version"
	}
	_, _ = fmt.Fprintf(v.out, "warning: the server runs %s (API revision %d) and this client %s (API revision %d): "+
		"the server may ignore options it doesn't know. Upgrade the server, or use a client of its version.\n",
		server, revision, buildinfo.Version(), buildinfo.APIRevision)
}
