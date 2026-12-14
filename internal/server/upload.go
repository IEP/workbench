package server

import (
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/ingest"
	"github.com/IEP/workbench/internal/server/rpc"
	"github.com/IEP/workbench/internal/workspace"
)

// A refused upload (too large, not allowed, malformed) usually arrives with much of its body still
// unsent. Answering and closing the connection at once makes the client's TCP stack see a reset while
// it is still sending, and browsers then report a network error instead of the answer. So before
// answering, the handler reads and discards what is left of the body, within a fixed bound: at most
// uploadDrainBytes, for at most uploadDrainTime. An upload that is still sending past either bound
// gets the answer and a closed connection. The size limit itself is enforced while staging (see
// ingest.Service.Upload): nothing drained here is ever staged.
//
// Two refusals are answered at once (see shouldDrain): a caller who isn't signed in, and a client that
// sent "Expect: 100-continue" and whose body was never read.
const (
	uploadDrainBytes = 32 << 20
	uploadDrainTime  = 10 * time.Second
)

// maxSkippedFieldBytes bounds the form fields before "file" that the upload reads past. Past it the
// upload is refused, and only the bounded drain reads further.
const maxSkippedFieldBytes = 1 << 20

// drainBound limits how much of a refused request body is read before answering.
type drainBound struct {
	bytes int64
	time  time.Duration
}

// NewUploadRoute is the file upload: a multipart POST (field "file") that streams the file into
// staging and answers with the draft's ImportPreview as protobuf JSON. Editors.
func NewUploadRoute(workspaces *workspace.Service, imports *ingest.Service, log *slog.Logger) Route {
	return Route{
		Pattern: "POST /api/workspaces/{ws}/uploads",
		Handler: uploadHandler(func(r *http.Request) (ingest.Preview, error) {
			return upload(r, workspaces, imports)
		}, drainBound{bytes: uploadDrainBytes, time: uploadDrainTime}, log),
	}
}

// uploadHandler answers with the preview upload returns, or with its error once the rest of the
// request body has been drained within bound.
func uploadHandler(upload func(*http.Request) (ingest.Preview, error), bound drainBound, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tracker := &readTracker{ReadCloser: r.Body}
		r.Body = tracker
		p, err := upload(r)
		if err != nil {
			if shouldDrain(r, err, tracker.read) {
				drainBody(w, r, bound)
			}
			WriteError(w, err, log)
			return
		}
		body, err := protojson.Marshal(rpc.PreviewToProto(p))
		if err != nil {
			WriteError(w, err, log)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body) //nolint:gosec // G705: protobuf JSON served as application/json, not HTML
	})
}

// shouldDrain says whether a refused upload's body is drained before answering. Not for a caller who
// isn't signed in: only someone the server knows may make it read a body it will discard. And not for
// a client still waiting for "100 Continue" (nothing was read): reading would tell it to send.
func shouldDrain(r *http.Request, refusal error, bodyRead bool) bool {
	if apperr.KindOf(refusal) == apperr.KindUnauthenticated {
		return false
	}
	return bodyRead || !strings.EqualFold(r.Header.Get("Expect"), "100-continue")
}

// drainBody discards what is left of the request body, reading at most bound.bytes for at most
// bound.time. It must run before the response is written: on HTTP/1 the body may be unavailable once
// the response has started.
func drainBody(w http.ResponseWriter, r *http.Request, bound drainBound) {
	rc := http.NewResponseController(w)
	// Without a read deadline (a ResponseWriter that doesn't support one), the byte bound still holds.
	if err := rc.SetReadDeadline(time.Now().Add(bound.time)); err == nil {
		defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
	}
	// A failed read (the deadline, the client giving up) just ends the drain early.
	_, _ = io.CopyN(io.Discard, r.Body, bound.bytes)
}

// readTracker notes whether anything has tried to read the body.
type readTracker struct {
	io.ReadCloser
	read bool
}

func (t *readTracker) Read(p []byte) (int, error) {
	t.read = true
	return t.ReadCloser.Read(p)
}

// upload stages the "file" part of the request and previews it. The part is not closed on failure:
// closing it would read the rest of it, however large.
func upload(r *http.Request, workspaces *workspace.Service, imports *ingest.Service) (ingest.Preview, error) {
	ctx := r.Context()
	caller, err := auth.RequireCaller(ctx)
	if err != nil {
		return ingest.Preview{}, err
	}
	ws, err := strconv.ParseInt(r.PathValue("ws"), 10, 64)
	if err != nil {
		return ingest.Preview{}, apperr.NotFound("Workspace not found")
	}
	access, err := workspaces.Require(ctx, ws, caller, entities.RoleEditor)
	if err != nil {
		return ingest.Preview{}, err
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return ingest.Preview{}, apperr.Invalid("Send the file as multipart/form-data in the field \"file\"")
	}
	part, err := filePart(mr, maxSkippedFieldBytes)
	if err != nil {
		return ingest.Preview{}, err
	}
	return imports.Upload(ctx, access, part, part.FileName(), "")
}

// filePart is the form's "file" part. The fields before it are read past, at most skipLimit bytes of
// them in all.
func filePart(mr *multipart.Reader, skipLimit int64) (*multipart.Part, error) {
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, apperr.Invalid("file is required")
		}
		if err != nil {
			return nil, apperr.Invalid("Could not read the upload: %v", err)
		}
		if part.FormName() == "file" {
			return part, nil
		}
		// Read past the field here, within the limit: NextPart would read past it without one.
		n, err := io.CopyN(io.Discard, part, skipLimit+1)
		if skipLimit -= n; skipLimit < 0 {
			return nil, apperr.TooLarge("The form fields before \"file\" are too large")
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, apperr.Invalid("Could not read the upload: %v", err)
		}
	}
}
