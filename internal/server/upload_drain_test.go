package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/ingest"
)

const stagedBeforeRefusal = 64 << 10

// refuseLargeUpload stands in for staging an upload over the limit: it reads up to the limit, then
// refuses.
func refuseLargeUpload(r *http.Request) (ingest.Preview, error) {
	_, _ = io.CopyN(io.Discard, r.Body, stagedBeforeRefusal)
	return ingest.Preview{}, apperr.TooLarge("The file is larger than 64 KiB, the most this server accepts.")
}

// countingReader is an endless body that counts the bytes read from it.
type countingReader struct{ n atomic.Int64 }

func (c *countingReader) Read(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return len(p), nil
}

func uploadErrorOf(t *testing.T, body []byte) string {
	t.Helper()
	var e struct{ Error string }
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("not a JSON error: %v %q", err, body)
	}
	return e.Error
}

// A refused upload reads no more of the body than the drain bound allows, however much is sent.
func TestUploadDrainIsBounded(t *testing.T) {
	const drainBytes = 1 << 20
	body := &countingReader{}
	h := uploadHandler(refuseLargeUpload, drainBound{bytes: drainBytes, time: time.Minute}, slog.New(slog.DiscardHandler))
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/1/uploads", io.NopCloser(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(uploadErrorOf(t, rec.Body.Bytes()), "larger than") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got, most := body.n.Load(), int64(stagedBeforeRefusal+drainBytes); got > most {
		t.Fatalf("read %d bytes of the body, want at most %d", got, most)
	}
}

// A client that sends its whole body before reading the answer (as browsers do) gets the 413 and its
// JSON body, both when the rest of the body fits the drain bound and when the client stalls past its
// time bound.
func TestUploadRefusalReachesClient(t *testing.T) {
	srv := httptest.NewServer(uploadHandler(refuseLargeUpload, drainBound{bytes: 8 << 20, time: 200 * time.Millisecond},
		slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)

	cases := []struct {
		name          string
		contentLength int
		sent          int
	}{
		{name: "whole body sent", contentLength: 4 << 20, sent: 4 << 20},
		{name: "client stalls", contentLength: 4 << 20, sent: 256 << 10},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			head := fmt.Sprintf("POST /api/workspaces/1/uploads HTTP/1.1\r\nHost: %s\r\nContent-Type: application/octet-stream\r\n"+
				"Content-Length: %d\r\n\r\n", srv.Listener.Addr(), c.contentLength)
			if _, err := io.WriteString(conn, head); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Write(bytes.Repeat([]byte("x"), c.sent)); err != nil {
				t.Fatalf("sending the body: %v", err)
			}
			res, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("reading the answer: %v", err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(uploadErrorOf(t, body), "larger than") {
				t.Fatalf("%d %s", res.StatusCode, body)
			}
		})
	}
}

// Form fields before "file" are read past within a fixed budget, however large they are.
func TestFilePartSkipsFieldsWithinBudget(t *testing.T) {
	const budget = 64 << 10
	endless := &countingReader{}
	head := "--b\r\nContent-Disposition: form-data; name=\"other\"\r\n\r\n"
	mr := multipart.NewReader(io.MultiReader(strings.NewReader(head), endless), "b")
	_, err := filePart(mr, budget)
	if e, ok := apperr.As(err); !ok || e.Kind != apperr.KindTooLarge {
		t.Fatalf("err = %v, want too large", err)
	}
	// The multipart reader reads ahead by at most its buffer.
	if got, most := endless.n.Load(), int64(budget+64<<10); got > most {
		t.Fatalf("read %d bytes of the field, want at most %d", got, most)
	}

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("other", "small")
	fw, _ := mw.CreateFormFile("file", "x.csv")
	_, _ = io.WriteString(fw, "a\n1\n")
	_ = mw.Close()
	part, err := filePart(multipart.NewReader(&form, mw.Boundary()), budget)
	if err != nil || part.FileName() != "x.csv" {
		t.Fatalf("small field before the file: %v", err)
	}
}

// A refusal before the body was read doesn't read it when the client waits for "100 Continue": doing
// so would tell it to send the body.
func TestUploadRefusalHonoursExpectContinue(t *testing.T) {
	refuse := func(*http.Request) (ingest.Preview, error) { return ingest.Preview{}, apperr.Forbidden("Not yours") }
	for _, expect := range []string{"100-continue", ""} {
		body := &countingReader{}
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces/1/uploads", io.NopCloser(body))
		if expect != "" {
			req.Header.Set("Expect", expect)
		}
		rec := httptest.NewRecorder()
		uploadHandler(refuse, drainBound{bytes: 1 << 20, time: time.Minute}, slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%q: %d %s", expect, rec.Code, rec.Body)
		}
		if drained := body.n.Load() > 0; drained != (expect == "") {
			t.Errorf("Expect %q: drained %d bytes", expect, body.n.Load())
		}
	}
}

// A caller who isn't signed in is answered without the server reading any of the body.
func TestUploadRefusalDoesNotDrainForTheUnauthenticated(t *testing.T) {
	body := &countingReader{}
	refuse := func(*http.Request) (ingest.Preview, error) {
		return ingest.Preview{}, apperr.Unauthenticated("Sign in first")
	}
	h := uploadHandler(refuse, drainBound{bytes: 1 << 20, time: time.Minute}, slog.New(slog.DiscardHandler))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/1/uploads", io.NopCloser(body)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := body.n.Load(); got != 0 {
		t.Fatalf("read %d bytes of the body, want none", got)
	}
}
