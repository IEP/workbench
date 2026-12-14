package assistant

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/config"
)

func TestBaseURLChecks(t *testing.T) {
	multi := &config.Config{Mode: config.ModeMulti}
	// Names resolve through a fixed table so the test doesn't depend on DNS.
	table := map[string][]string{
		"localhost":         {"127.0.0.1", "::1"},
		"api.example.com":   {"93.184.215.14"},
		"mixed.example.com": {"93.184.215.14", "10.0.0.5"},
	}
	lookup := func(_ context.Context, host string) ([]net.IPAddr, error) {
		if ip := net.ParseIP(host); ip != nil {
			return []net.IPAddr{{IP: ip}}, nil
		}
		var out []net.IPAddr
		for _, s := range table[host] {
			out = append(out, net.IPAddr{IP: net.ParseIP(s)})
		}
		if out == nil {
			return nil, errors.New("no such host")
		}
		return out, nil
	}
	tests := []struct {
		name    string
		cfg     *config.Config
		url     string
		want    string
		wantErr string
	}{
		{"loopback", multi, "http://127.0.0.1:11434/v1", "", "private address"},
		{"metadata", multi, "http://169.254.169.254/latest", "", "private address"},
		{"ipv6 loopback", multi, "http://[::1]:8080/v1", "", "private address"},
		{"private", multi, "http://10.1.2.3/v1", "", "private address"},
		{"localhost", multi, "http://localhost/v1", "", "private address"},
		{"any address private", multi, "https://mixed.example.com/v1", "", "private address"},
		{"file", multi, "file:///etc/passwd", "", "must be http or https"},
		{"credentials", multi, "http://user:pw@example.com/v1", "", "plain host URL"},
		{"gopher", multi, "gopher://example.com", "", "must be http or https"},
		{"blank", multi, "  ", "", "baseUrl is required"},
		{"unresolvable", multi, "https://nowhere.invalid/v1", "", "doesn't resolve"},
		{"public", multi, "https://api.example.com/v1/", "https://api.example.com/v1", ""},
		{"single mode allows private", &config.Config{Mode: config.ModeSingle}, "http://localhost:11434/v1", "http://localhost:11434/v1", ""},
		{
			"setting allows private", &config.Config{Mode: config.ModeMulti, LLM: config.LLM{AllowPrivateBaseURLs: null.BoolFrom(true)}},
			"http://10.1.2.3/v1", "http://10.1.2.3/v1", "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := &Keys{cfg: tt.cfg, lookup: lookup}
			got, err := k.checkBaseURL(context.Background(), tt.url)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("checkBaseURL(%q) = %q, %v; want error containing %q", tt.url, got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("checkBaseURL(%q) = %q, %v; want %q", tt.url, got, err, tt.want)
			}
		})
	}
}
