package duck

import (
	"regexp"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
)

// Quoting helpers for SQL the server itself generates (never applied to user-written SQL).

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

// IsValidIdentifier reports whether s is a plain identifier (letters, digits and _, not starting
// with a digit, at most 63 characters), which is safe to use as a table name.
func IsValidIdentifier(s string) bool { return identRe.MatchString(s) }

// RequireIdentifier refuses names that aren't plain identifiers.
func RequireIdentifier(s string) error {
	if !IsValidIdentifier(s) {
		return apperr.Invalid("Invalid name '%s': use letters, digits and _, starting with a letter or _ (max 63).", s)
	}
	return nil
}

// Ident is a double-quoted identifier.
func Ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// String is a single-quoted string literal. DuckDB has no backslash escapes in standard strings.
func String(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// trailerRe matches what may follow a statement's closing ";": whitespace and comments.
var trailerRe = regexp.MustCompile(`(?s)^(\s|--[^\n]*|/\*.*?\*/)*$`)

// WithoutTerminator is the statement without its closing ";" (and comments after it), so it can be
// wrapped as a subquery or prefixed with EXPLAIN. A ";" inside a literal or comment is left alone:
// what follows it isn't just a trailer. Wrapping is safe whatever the text: the engine runs only
// single statements, so text that escapes a wrapper is refused, not run.
func WithoutTerminator(sql string) string {
	s := strings.TrimSpace(sql)
	for i := strings.LastIndex(s, ";"); i >= 0; i = strings.LastIndex(s, ";") {
		if !trailerRe.MatchString(s[i+1:]) {
			break
		}
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// Subquery is sql wrapped for use in FROM: the newline keeps a trailing "--" comment from swallowing
// the closing parenthesis.
func Subquery(sql string) string { return "(\n" + WithoutTerminator(sql) + "\n)" }
