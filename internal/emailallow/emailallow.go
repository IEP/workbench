// Package emailallow decides which email addresses may sign in. An entry is a whole address
// (alice@example.com), a domain (example.com: its addresses, not its subdomains') or a wildcard
// (*.example.com: addresses of any subdomain, not of example.com itself). Matching ignores ASCII case only.
package emailallow

import (
	"fmt"
	"strings"
)

type kind int

const (
	address kind = iota
	domain
	subdomains
)

type entry struct {
	kind  kind
	value string // the address, the domain, or ".example.com" for a wildcard
}

// List is a parsed allowlist. The empty list allows everyone.
type List struct{ entries []entry }

// Parse reads allowlist entries, refusing any that could never match.
func Parse(raw []string) (List, error) {
	var l List
	for _, r := range raw {
		e, err := parseEntry(r)
		if err != nil {
			return List{}, err
		}
		l.entries = append(l.entries, e)
	}
	return l, nil
}

func parseEntry(raw string) (entry, error) {
	s := asciiLower(strings.TrimSpace(raw))
	switch {
	case s == "":
		return entry{}, fmt.Errorf("empty entry")
	case strings.Contains(s, "@"):
		local, dom, _ := strings.Cut(s, "@")
		if local == "" {
			return entry{}, fmt.Errorf("%q: write a domain without the @", raw)
		}
		if strings.ContainsAny(local, " \t*") || !validDomain(dom) {
			return entry{}, fmt.Errorf("%q is not an email address (wildcards are only for domains: *.example.com)", raw)
		}
		return entry{kind: address, value: s}, nil
	case strings.HasPrefix(s, "*."):
		if !validDomain(s[2:]) {
			return entry{}, fmt.Errorf("%q: a wildcard is written *.example.com", raw)
		}
		return entry{kind: subdomains, value: s[1:]}, nil
	default:
		if !validDomain(s) {
			return entry{}, fmt.Errorf("%q is not a domain, an email address or *.domain", raw)
		}
		return entry{kind: domain, value: s}, nil
	}
}

// validDomain accepts dot-separated labels of letters, digits and hyphens (punycode included).
func validDomain(s string) bool {
	if s == "" {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// asciiLower lowercases A-Z only. Unicode case mapping would let a different address match an entry:
// strings.ToLower turns the Kelvin sign (U+212A) into "k" and U+0130 into "i".
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// Empty reports whether the list allows everyone.
func (l List) Empty() bool { return len(l.entries) == 0 }

// Allows reports whether an address may sign in. Callers must only pass addresses the provider verified.
func (l List) Allows(email string) bool {
	if l.Empty() {
		return true
	}
	email = asciiLower(strings.TrimSpace(email))
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 {
		return false
	}
	dom := email[at+1:]
	for _, e := range l.entries {
		switch e.kind {
		case address:
			if email == e.value {
				return true
			}
		case domain:
			if dom == e.value {
				return true
			}
		case subdomains:
			// The leading dot keeps evilexample.com out of *.example.com.
			if strings.HasSuffix(dom, e.value) {
				return true
			}
		}
	}
	return false
}
