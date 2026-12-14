package remote

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// proxy is a forward proxy on loopback that a fetcher's httpfs sends every request through, so each
// connection it makes (redirects included, whatever DNS answers by then) is checked by the address
// rule when it is dialed. https goes through CONNECT tunnels; plain http is forwarded.
type proxy struct {
	ln      net.Listener
	srv     *http.Server
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
	forward *http.Transport
	// refused records that a destination was refused, to explain the error httpfs reports.
	refused atomic.Bool

	mu      sync.Mutex
	tunnels map[net.Conn]struct{}
}

// startProxy listens on 127.0.0.1 at a random port. Close it when the fetcher is done.
func startProxy(rule AddressRule) (*proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	dialer := checkedDialer(rule)
	p := &proxy{ln: ln, dial: dialer.DialContext, tunnels: map[net.Conn]struct{}{}}
	p.forward = &http.Transport{Proxy: nil, DialContext: p.dialChecked, ResponseHeaderTimeout: 60 * time.Second}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Addr is host:port for DuckDB's http_proxy setting.
func (p *proxy) Addr() string { return p.ln.Addr().String() }

func (p *proxy) dialChecked(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := p.dial(ctx, network, addr)
	if errors.Is(err, errPrivate) {
		p.refused.Store(true)
	}
	return c, err
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "only absolute http URLs", http.StatusBadRequest)
		return
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Header.Del("Proxy-Connection")
	out.Header.Del("Proxy-Authorization")
	resp, err := p.forward.RoundTrip(out)
	if err != nil {
		p.fail(w, err)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *proxy) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, errPrivate) {
		http.Error(w, "destination refused: private address", http.StatusForbidden)
		return
	}
	http.Error(w, "proxy: "+err.Error(), http.StatusBadGateway)
}

func (p *proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	upstream, err := p.dialChecked(r.Context(), "tcp", r.Host)
	if err != nil {
		p.fail(w, err)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "no tunnel", http.StatusInternalServerError)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	p.track(client, upstream)
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		p.untrack(client, upstream)
		return
	}
	go func() {
		defer p.untrack(client, upstream)
		done := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(upstream, buf); done <- struct{}{} }()
		go func() { _, _ = io.Copy(client, upstream); done <- struct{}{} }()
		<-done
	}()
}

func (p *proxy) track(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		p.tunnels[c] = struct{}{}
	}
}

func (p *proxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
		delete(p.tunnels, c)
	}
}

// Close stops the proxy and its open tunnels.
func (p *proxy) Close() {
	_ = p.srv.Close()
	p.forward.CloseIdleConnections()
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.tunnels {
		_ = c.Close()
	}
}
