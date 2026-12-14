// Package rpc implements the Connect services: each handler checks who is calling, calls a service and
// maps entities to protobuf messages. Errors are mapped to Connect codes in one place (ErrorInterceptor).
package rpc

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

// ErrorCodeHeader carries a machine-readable detail of an error, such as DuckDB's error class
// ("Binder", "Catalog", "Parser"…).
const ErrorCodeHeader = "Workbench-Error-Code"

// ToConnect turns a service error into what the caller sees. Errors not meant for callers are logged
// and reported as internal, without their text.
func ToConnect(err error, log *slog.Logger) error {
	if err == nil {
		return nil
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	}
	if e, ok := apperr.As(err); ok {
		out := connect.NewError(codeOf(e.Kind), errors.New(e.Msg))
		if e.Code != "" {
			out.Meta().Set(ErrorCodeHeader, e.Code)
		}
		return out
	}
	var de *duck.Error
	if errors.As(err, &de) {
		// The caller's SQL was refused or failed: show DuckDB's message. Running out of the workspace's
		// memory is a limit, not a mistake in the SQL.
		code := connect.CodeInvalidArgument
		if de.OutOfMemory {
			code = connect.CodeResourceExhausted
		}
		out := connect.NewError(code, errors.New(de.Message))
		out.Meta().Set(ErrorCodeHeader, de.Kind)
		return out
	}
	if errors.Is(err, entities.ErrNotFound) {
		return connect.NewError(connect.CodeNotFound, errors.New("Not found")) //nolint:staticcheck // shown to the user
	}
	log.Error("request failed", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("Internal error")) //nolint:staticcheck // shown to the user
}

func codeOf(k apperr.Kind) connect.Code {
	switch k {
	case apperr.KindInvalid:
		return connect.CodeInvalidArgument
	case apperr.KindUnauthenticated:
		return connect.CodeUnauthenticated
	case apperr.KindForbidden:
		return connect.CodePermissionDenied
	case apperr.KindNotFound:
		return connect.CodeNotFound
	case apperr.KindConflict:
		return connect.CodeAlreadyExists
	case apperr.KindTooLarge, apperr.KindTooManyRequests:
		return connect.CodeResourceExhausted
	case apperr.KindUnavailable:
		return connect.CodeUnavailable
	}
	return connect.CodeInternal
}

// HTTPStatus is the plain-HTTP status for a service error (uploads and other non-RPC endpoints), and
// the message and code to show.
func HTTPStatus(err error, log *slog.Logger) (status int, message, code string) {
	ce := new(connect.Error)
	if !errors.As(ToConnect(err, log), &ce) {
		return http.StatusInternalServerError, "Internal error", ""
	}
	status = httpStatusOf(ce.Code())
	// Connect has one code for "too large" and "too many requests"; HTTP tells them apart.
	if e, ok := apperr.As(err); ok && e.Kind == apperr.KindTooManyRequests {
		status = http.StatusTooManyRequests
	}
	return status, ce.Message(), ce.Meta().Get(ErrorCodeHeader)
}

func httpStatusOf(c connect.Code) int {
	switch c {
	case connect.CodeInvalidArgument:
		return http.StatusBadRequest
	case connect.CodeUnauthenticated:
		return http.StatusUnauthorized
	case connect.CodePermissionDenied:
		return http.StatusForbidden
	case connect.CodeNotFound:
		return http.StatusNotFound
	case connect.CodeAlreadyExists:
		return http.StatusConflict
	case connect.CodeResourceExhausted:
		return http.StatusRequestEntityTooLarge
	case connect.CodeUnavailable:
		return http.StatusBadGateway
	case connect.CodeCanceled:
		return 499
	}
	return http.StatusInternalServerError
}

// ErrorInterceptor maps every handler's errors with ToConnect.
func ErrorInterceptor(log *slog.Logger) connect.Interceptor { return errorInterceptor{log: log} }

type errorInterceptor struct{ log *slog.Logger }

func (i errorInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		res, err := next(ctx, req)
		return res, ToConnect(err, i.log)
	}
}

func (i errorInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (i errorInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		return ToConnect(next(ctx, conn), i.log)
	}
}
