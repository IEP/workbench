package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
)

// upload sends a local file to the workspace's upload endpoint and returns the draft's preview.
func (s *services) upload(ctx context.Context, ws int64, path string) (*v1.ImportPreview, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// The body is written by a goroutine as the request reads it. On every return the pipe is closed
	// (which stops the writer if the request ended early) and the writer is waited for, so the file
	// stays open for as long as it is read.
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	written := make(chan error, 1)
	go func() {
		err := writeUpload(mw, f, filepath.Base(path))
		// CloseWithError always returns nil.
		_ = pw.CloseWithError(err)
		written <- err
	}()
	waited := false
	wait := func() error {
		if waited {
			return nil
		}
		waited = true
		_ = pr.Close() // always returns nil
		return <-written
	}
	defer func() { _ = wait() }()

	url := fmt.Sprintf("%s/api/workspaces/%d/uploads", s.baseURL, ws)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, pr)
	if err != nil {
		return nil, err
	}
	for k, vs := range s.headers {
		req.Header[k] = vs
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := s.http.Do(req)
	if err != nil {
		// A file that can't be read fails the request too: say so, not that the server is unreachable.
		if werr := wait(); werr != nil && !errors.Is(werr, io.ErrClosedPipe) {
			return nil, werr
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{Code: ExitUnavailable, Err: err, Message: fmt.Sprintf(
			"cannot reach the workbench server at %s (%v); is it running? Set --server or %s", s.baseURL, err, envServer)}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, uploadError(res.StatusCode, body)
	}
	var p v1.ImportPreview
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("unexpected upload response: %w", err)
	}
	return &p, nil
}

// writeUpload writes the multipart body: the file in the field "file", then the closing boundary.
func writeUpload(mw *multipart.Writer, f io.Reader, name string) error {
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return fmt.Errorf("read the file: %w", err)
	}
	return mw.Close()
}

// uploadError reads the {"error", "code"} body of a failed upload, falling back to the status.
func uploadError(status int, body []byte) error {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	msg := http.StatusText(status)
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		msg = e.Error
	} else if t := strings.TrimSpace(string(body)); t != "" && len(t) < 500 {
		msg = t
	}
	code := ExitFailure
	switch {
	case status == http.StatusUnauthorized:
		return &Error{Code: ExitAuth, Message: "not signed in: " + msg + " (pass --token or set " + envToken + ")"}
	case status == http.StatusForbidden:
		return &Error{Code: ExitAuth, Message: "permission denied: " + msg}
	case status == http.StatusNotFound:
		return &Error{Code: ExitNotFound, Message: "not found: " + msg}
	case status >= 400 && status < 500:
		code = ExitInvalid
	}
	return &Error{Code: code, Message: "upload failed: " + msg}
}
