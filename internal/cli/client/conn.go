package client

import (
	"context"
	"net/http"

	"connectrpc.com/connect"
)

// viaHeader tells the server a request comes from the CLI, so each CLI edit to a notebook cell is
// kept as its own revision in the history.
const viaHeader = "X-Workbench-Via"

func requestHeaders(token string) http.Header {
	h := http.Header{}
	h.Set(viaHeader, "cli")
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
