package emailallow

import "testing"

func TestAllows(t *testing.T) {
	l, err := Parse([]string{"Alice@Partner.io", " example.com ", "*.corp.example.org"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		email string
		want  bool
	}{
		{"alice@partner.io", true},
		{"ALICE@partner.IO", true},
		{"bob@partner.io", false},
		{"anyone@example.com", true},
		{"anyone@Example.COM", true},
		{"anyone@eu.example.com", false},  // a domain doesn't cover its subdomains
		{"anyone@evilexample.com", false}, // nor look-alikes
		{"anyone@eu.corp.example.org", true},
		{"anyone@a.b.corp.example.org", true},
		{"anyone@corp.example.org", false}, // a wildcard doesn't cover the domain itself
		{"anyone@evilcorp.example.org", false},
		{"anyone@example.com.evil.io", false},
		{"\u212Aate@example.com", true},            // any local part at an allowed domain
		{"al\u0130ce@partner.io", false},           // İ isn't i: no Unicode case mapping
		{"anyone@\u212Aample.com", false},          // nor K (Kelvin sign) in a domain
		{"anyone@eu.corp.example.or\u0261", false}, // nor look-alike letters
		{"no-at-sign", false},
		{"@example.com", false},
		{"", false},
	}
	for _, c := range cases {
		if got := l.Allows(c.email); got != c.want {
			t.Errorf("Allows(%q) = %v, want %v", c.email, got, c.want)
		}
	}
}

func TestEmptyListAllowsEveryone(t *testing.T) {
	l, err := Parse(nil)
	if err != nil || !l.Empty() || !l.Allows("anyone@anywhere.io") {
		t.Fatalf("empty list: %v %v", l, err)
	}
}

func TestParseRefusesEntriesThatNeverMatch(t *testing.T) {
	for _, bad := range []string{
		"", " ", "*", "*example.com", "*.", "*.*.example.com", "ex*mple.com",
		"@example.com", "a@*.example.com", "a@", "a@b@c.com", "*@example.com",
		"example..com", ".example.com", "-bad.com", "exa mple.com", "https://example.com",
		"exam\u212Ale.com", "*.\u212A.com",
	} {
		if _, err := Parse([]string{"example.com", bad}); err == nil {
			t.Errorf("Parse accepted %q", bad)
		}
	}
}
