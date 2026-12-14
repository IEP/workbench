package duck

import (
	"context"
	"errors"
	"strings"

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
