package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/IEP/workbench/internal/apperr"
)

// AddressRule says whether the server may connect to an address on a user's behalf (URL downloads, S3
// endpoints, database hosts). Nil allows every address.
type AddressRule func(ip net.IP) bool

const maxRedirects = 5

// ErrPrivate is a destination CheckedDialer refused, recognized through the HTTP client's error wrapping.
var ErrPrivate = errors.New("private address")

func privateRefusal() error {
	return apperr.Invalid("This source is at a private address; an administrator can allow that with imports.allow_private_hosts = true")
}

// newClient is the client downloading URLs: no proxy (the check must see the real destination), every
// connection's address checked by rule as it is dialed (so a DNS answer that changes after a check, or a
// redirect to an internal host, is refused too), at most maxRedirects redirects, http(s) only.
func newClient(rule AddressRule) *http.Client {
	dialer := CheckedDialer(rule)
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			MaxIdleConns:          4,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return apperr.Invalid("The URL redirects more than %d times", maxRedirects)
			}
			if _, err := CheckURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}

// CheckedDialer dials only addresses rule allows, checking the address actually connected to (so a DNS
// answer that changes after a check is refused too).
func CheckedDialer(rule AddressRule) *net.Dialer {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if rule != nil {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip := net.ParseIP(host); ip == nil || !rule(ip) {
				return ErrPrivate
			}
			return nil
		}
	}
	return dialer
}

// Download writes the URL's content to path (created, never overwritten), refusing more than limit
// bytes. Returns the bytes written; on failure path is removed.
func (im *Importer) Download(ctx context.Context, rawURL, path string, limit int64) (int64, error) {
	u, err := CheckURL(rawURL)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, apperr.Invalid("Not a valid URL")
	}
	req.Header.Set("User-Agent", "workbench")
	resp, err := im.client.Do(req)
	if err != nil {
		return 0, downloadError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, apperr.Invalid("Could not download the URL: the server answered %s", resp.Status)
	}
	if resp.ContentLength > limit {
		return 0, apperr.TooLarge("The file is larger than %d MiB, the most this server accepts.", limit>>20)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, fmt.Errorf("stage download: %w", err)
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		err = downloadError(err)
	case n > limit:
		err = apperr.TooLarge("The file is larger than %d MiB, the most this server accepts.", limit>>20)
	}
	if err != nil {
		_ = os.Remove(path)
		return 0, err
	}
	return n, nil
}

// downloadError explains a failed download without the client's internals.
func downloadError(err error) error {
	if e, ok := apperr.As(err); ok {
		return e
	}
	if errors.Is(err, ErrPrivate) {
		return privateRefusal()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 && strings.HasPrefix(msg, "dial ") {
		msg = msg[i+2:]
	}
	return apperr.Invalid("Could not download the URL: %s", msg)
}

// resolveChecked resolves host and refuses it when any of its addresses breaks the rule; it returns the
// addresses to connect to, in the resolver's order (none without a rule: connect by name).
func (im *Importer) resolveChecked(ctx context.Context, host string) ([]net.IP, error) {
	if im.rule == nil {
		return nil, nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if !im.rule(ip) {
			return nil, privateRefusal()
		}
		return []net.IP{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, apperr.Invalid("The host %s doesn't resolve", host)
	}
	ips := make([]net.IP, len(addrs))
	for i, a := range addrs {
		if !im.rule(a.IP) {
			return nil, privateRefusal()
		}
		ips[i] = a.IP
	}
	return ips, nil
}
