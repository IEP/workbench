// Package apperr holds the errors services report to callers. The transport maps each Kind to its own
// status (a Connect code, or an HTTP status for plain endpoints); the message is shown to the user.
package apperr

import (
	"errors"
	"fmt"
)

// Kind says what went wrong from the caller's point of view.
type Kind int

// The kinds. KindInternal is the zero value on purpose: an error nobody classified is not the caller's
// to see.
const (
	KindInternal Kind = iota
	KindInvalid
	KindUnauthenticated
	KindForbidden
	KindNotFound
	KindConflict
	KindTooLarge
	KindTooManyRequests
	KindUnavailable
)

// Error is an error meant for the caller: its message is safe to show.
type Error struct {
	Kind Kind
	Msg  string
	// Code is an optional machine-readable detail, such as DuckDB's error class.
	Code string
}

// Error is the message for the caller.
func (e *Error) Error() string { return e.Msg }

func newf(k Kind, format string, args ...any) *Error {
	return &Error{Kind: k, Msg: fmt.Sprintf(format, args...)}
}

// Invalid is for input the caller can correct.
func Invalid(format string, args ...any) *Error { return newf(KindInvalid, format, args...) }

// Unauthenticated is for a caller who isn't signed in, or whose session or token no longer works.
func Unauthenticated(format string, args ...any) *Error {
	return newf(KindUnauthenticated, format, args...)
}

// Forbidden is for a signed-in caller whose role or token doesn't allow the action.
func Forbidden(format string, args ...any) *Error { return newf(KindForbidden, format, args...) }

// NotFound is for something that doesn't exist, or that the caller may not know exists.
func NotFound(format string, args ...any) *Error { return newf(KindNotFound, format, args...) }

// Conflict is for an action the current state rules out: a taken name, an object in use, a rebuild
// already running.
func Conflict(format string, args ...any) *Error { return newf(KindConflict, format, args...) }

// TooLarge is for input over a configured size limit.
func TooLarge(format string, args ...any) *Error { return newf(KindTooLarge, format, args...) }

// TooManyRequests is for a caller who is being throttled.
func TooManyRequests(format string, args ...any) *Error {
	return newf(KindTooManyRequests, format, args...)
}

// Unavailable is for a dependency (a remote data source, an LLM provider) that can't be reached right now.
func Unavailable(format string, args ...any) *Error {
	return newf(KindUnavailable, format, args...)
}

// As returns the caller-facing error inside err, if any.
func As(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}

// KindOf is the Kind of err, KindInternal for errors not meant for the caller.
func KindOf(err error) Kind {
	if e, ok := As(err); ok {
		return e.Kind
	}
	return KindInternal
}
