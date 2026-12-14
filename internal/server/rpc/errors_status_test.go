package rpc

import (
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

func TestHTTPStatus(t *testing.T) {
	cases := []struct {
		err  error
		want int
		code string
	}{
		{apperr.TooLarge("big"), http.StatusRequestEntityTooLarge, ""},
		{apperr.TooManyRequests("slow down"), http.StatusTooManyRequests, ""},
		{apperr.NotFound("gone"), http.StatusNotFound, ""},
		{&duck.Error{Kind: "Catalog", Message: "no table"}, http.StatusBadRequest, "Catalog"},
		{&duck.Error{Kind: "OutOfMemory", Message: "could not allocate", OutOfMemory: true}, http.StatusRequestEntityTooLarge, "OutOfMemory"},
		{entities.ErrNotFound, http.StatusNotFound, ""},
		{errors.New("secret detail"), http.StatusInternalServerError, ""},
	}
	for _, c := range cases {
		status, msg, code := HTTPStatus(c.err, slog.New(slog.DiscardHandler))
		if status != c.want || code != c.code {
			t.Errorf("%v: got %d %q, want %d %q", c.err, status, code, c.want, c.code)
		}
		if status == http.StatusInternalServerError && msg != "Internal error" {
			t.Errorf("internal errors must not leak their text: %q", msg)
		}
	}
}
