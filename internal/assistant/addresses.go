package assistant

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/netaddr"
)

// A user-supplied endpoint is a request the server makes on their behalf: http(s) only, no
// credentials in the URL, and (unless allowed) no private, loopback or link-local destinations,
// checked again on every use. The server then connects to exactly the address it checked.

// lookupFunc resolves a host name to its addresses (net.DefaultResolver.LookupIPAddr; tests swap it).
type lookupFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

// checkBaseURL validates a base URL and returns it without trailing slashes.
func (k *Keys) checkBaseURL(ctx context.Context, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", apperr.Invalid("baseUrl is required for an OpenAI-compatible provider")
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil {
		return "", apperr.Invalid("baseUrl isn't a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", apperr.Invalid("baseUrl must be http or https")
	}
	if u.User != nil || u.Hostname() == "" || u.Opaque != "" {
		return "", apperr.Invalid("baseUrl must be a plain host URL")
	}
	if _, err := k.resolveChecked(ctx, u.Hostname()); err != nil {
		return "", err
	}
	return u.String(), nil
}

// resolveChecked is the host's first address, after checking that every address it resolves to is
// allowed.
func (k *Keys) resolveChecked(ctx context.Context, host string) (net.IP, error) {
	addrs, err := k.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, apperr.Invalid("baseUrl host doesn't resolve")
	}
	if !k.cfg.AllowPrivateBaseURLs() {
		for _, a := range addrs {
			if !netaddr.IsPublic(a.IP) {
				return nil, apperr.Invalid("baseUrl points at a private address; an administrator can allow that " +
					"with llm.allow_private_base_urls = true")
			}
		}
	}
	return addrs[0].IP, nil
}
