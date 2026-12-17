package duck

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"

	duckdb "github.com/duckdb/duckdb-go/v2"
)

// Error is DuckDB's answer to SQL it refused or a query that failed (bad SQL, a missing table, a
// value that doesn't convert, out of memory, …). Its message is meant for the caller.
type Error struct {
	// What kind of failure, as DuckDB names it: Parser, Binder, Catalog, Conversion, OutOfMemory, …
	Kind string
	// DuckDB's message, without the "Kind Error: " prefix DuckDB adds.
	Message string
	// OutOfMemory says the workspace's memory limit was reached.
	OutOfMemory bool
}

func (e *Error) Error() string { return e.Message }

// FirstLine is the message without the position marker and hints DuckDB adds on later lines.
func (e *Error) FirstLine() string {
	m := strings.TrimSpace(e.Message)
	if i := strings.IndexByte(m, '\n'); i > 0 {
		return strings.TrimSpace(m[:i])
	}
	return m
}

// wrap turns a driver error into an *Error, or into the context's error when the query was interrupted
// because its context ended. Other errors pass unchanged.
func wrap(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil && isInterrupt(err) {
		return ctxErr
	}
	var de *duckdb.Error
	if errors.As(err, &de) {
		return newError(de.Msg, de.Type == duckdb.ErrorTypeOutOfMemory)
	}
	return err
}

// newError reads DuckDB's "<Kind> Error: <message>" form.
func newError(msg string, oom bool) *Error {
	kind, rest, ok := strings.Cut(msg, " Error: ")
	if !ok || strings.ContainsAny(kind, "\n:") {
		return &Error{Kind: "Error", Message: strings.TrimSpace(msg), OutOfMemory: oom}
	}
	return &Error{Kind: strings.ReplaceAll(kind, " ", ""), Message: strings.TrimSpace(rest), OutOfMemory: oom}
}

func isInterrupt(err error) bool {
	var de *duckdb.Error
	if errors.As(err, &de) && de.Type == duckdb.ErrorTypeInterrupt {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		strings.Contains(err.Error(), "INTERRUPT Error") || strings.Contains(err.Error(), "Interrupted")
}

// Detail is the message without the LINE marker DuckDB adds at the end, hints kept.
func (e *Error) Detail() string {
	m := e.Message
	if i := strings.Index(m, "\nLINE "); i >= 0 {
		m = m[:i]
	}
	return strings.TrimSpace(m)
}

// markerRe is DuckDB's error marker: the failing line (cut to a window, with "..." where cut) and a
// line of carets under the error.
var markerRe = regexp.MustCompile(`(?m)^(LINE (\d+): )(.*)\n( *)(\^+)`)

// Location is where the error is in sqlText, the statement that failed, as byte offsets, read from the
// marker DuckDB adds (DuckDB's error data has no position otherwise); ok is false when it has none. A
// single caret covers the name it points at.
func (e *Error) Location(sqlText string) (start, end int, ok bool) {
	mm := markerRe.FindStringSubmatch(e.Message)
	if mm == nil {
		return 0, 0, false
	}
	n, err := strconv.Atoi(mm[2])
	lines := strings.Split(sqlText, "\n")
	if err != nil || n < 1 || n > len(lines) {
		return 0, 0, false
	}
	lineStart := 0
	for _, l := range lines[:n-1] {
		lineStart += len(l) + 1
	}
	line := strings.TrimSuffix(lines[n-1], "\r")
	// The window shown: where it starts in the line.
	shown := mm[3]
	from := 0
	if s, cut := strings.CutPrefix(shown, "..."); cut {
		s = strings.TrimSuffix(s, "...")
		i := strings.Index(line, s)
		if i < 0 {
			return lineStart, lineStart + len(line), true
		}
		from = i - len("...") // the dots take three columns of the caret line
	}
	// The caret's column counts display width, as DuckDB renders: control characters none, wide
	// characters two.
	col := len(mm[4]) - len(mm[1])
	pos := walkWidth(line, from, col)
	stop := walkWidth(line, pos, len(mm[5]))
	if len(mm[5]) == 1 {
		stop = max(stop, wordEnd(line, pos))
	}
	return lineStart + pos, lineStart + stop, true
}

// walkWidth is the byte offset in line reached from byte offset at after cols display columns, at most
// the line's end. at may be negative: those columns are before the line.
func walkWidth(line string, at, cols int) int {
	for at < 0 && cols > 0 {
		at++
		cols--
	}
	for at < len(line) && cols > 0 {
		r, size := utf8.DecodeRuneInString(line[at:])
		cols -= runeWidth(r)
		at += size
	}
	for at < len(line) {
		// Characters of no width (tabs, combining marks) get no caret of their own.
		r, size := utf8.DecodeRuneInString(line[at:])
		if runeWidth(r) > 0 {
			break
		}
		at += size
	}
	return at
}

func runeWidth(r rune) int {
	if unicode.IsControl(r) || unicode.In(r, unicode.Mn, unicode.Me) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

// wordEnd is the end of the identifier (or quoted name) starting at byte offset at.
func wordEnd(line string, at int) int {
	if at >= len(line) {
		return at
	}
	if line[at] == '"' {
		if i := strings.IndexByte(line[at+1:], '"'); i >= 0 {
			return at + i + 2
		}
		return len(line)
	}
	end := at
	for end < len(line) {
		r, size := utf8.DecodeRuneInString(line[end:])
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		end += size
	}
	return end
}
