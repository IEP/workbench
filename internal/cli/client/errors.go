package client

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
)

// Exit codes of failed commands.
const (
	ExitFailure     = 1   // anything else
	ExitInvalid     = 2   // the request was rejected as invalid
	ExitAuth        = 3   // not signed in, or not allowed
	ExitNotFound    = 4   // no such workspace, table, notebook…
	ExitUnavailable = 5   // the server can't be reached
	ExitCanceled    = 130 // interrupted
)

// Error is a command failure with a readable message and an exit code.
type Error struct {
	Message string
	Code    int
	Err     error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Err }

// ExitCode is the process exit code for an error returned by a client command: 0 for nil, the
// command's own code for an *Error, otherwise 1.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ExitFailure
}

// describeError turns RPC failures into messages that say what to do about them.
func describeError(err error, server string) error {
	var e *Error
	if errors.As(err, &e) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Message: "canceled", Code: ExitCanceled, Err: err}
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return &Error{Message: err.Error(), Code: ExitFailure, Err: err}
	}
	msg := ce.Message()
	switch ce.Code() {
	case connect.CodeUnauthenticated:
		return &Error{Code: ExitAuth, Err: err, Message: "not signed in: " + orDefault(msg, "the server wants a token") +
			" (pass --token or set " + envToken + "; create a token in the web UI on your account page)"}
	case connect.CodePermissionDenied:
		return &Error{Code: ExitAuth, Err: err, Message: "permission denied: " + orDefault(msg, "your role or token scope does not allow this")}
	case connect.CodeNotFound:
		return &Error{Code: ExitNotFound, Err: err, Message: "not found: " + orDefault(msg, "no such object")}
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodeAlreadyExists, connect.CodeOutOfRange:
		return &Error{Code: ExitInvalid, Err: err, Message: orDefault(msg, ce.Code().String())}
	case connect.CodeResourceExhausted:
		return &Error{Code: ExitInvalid, Err: err, Message: "limit reached: " + msg}
	case connect.CodeUnavailable:
		return &Error{Code: ExitUnavailable, Err: err, Message: fmt.Sprintf(
			"cannot reach the workbench server at %s (%s); is it running? Set --server or %s", server, msg, envServer)}
	case connect.CodeDeadlineExceeded:
		return &Error{Code: ExitFailure, Err: err, Message: "timed out: " + msg}
	case connect.CodeCanceled:
		return &Error{Code: ExitCanceled, Err: err, Message: "canceled"}
	case connect.CodeUnimplemented:
		return &Error{Code: ExitFailure, Err: err, Message: "the server does not support this call (" + msg + "); is --server a workbench server of the same version?"}
	default:
		return &Error{Code: ExitFailure, Err: err, Message: fmt.Sprintf("server error (%s): %s", ce.Code(), msg)}
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// usageError is an invalid combination of arguments or flags.
func usageError(format string, args ...any) error {
	return &Error{Message: fmt.Sprintf(format, args...), Code: ExitInvalid}
}
