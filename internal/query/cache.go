package query

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
)

// Results of notebook cells are kept so a notebook opened again shows them without running anything.
// An entry is keyed by what ran (the SQL, the parameter values it uses, the row limit), never by the
// cell a client names, and holds the workspace's data version from before the run: it is served only
// while that version is current, so any change to the data, or to the SQL, is a miss. Entries are
// files in the workspace's directory, outside the files directory SQL can read, and go with it.
// Results computed from more than the data (now(), random(), remote reads) aren't detected.

const (
	// cacheEntryMax is the largest result kept, as JSON rows; bigger ones are just not cached.
	cacheEntryMax = 32 << 20
	// cacheWorkspaceMax is what a workspace's entries may take; the least recently used go first.
	cacheWorkspaceMax = 256 << 20
)

// cacheFormat is bumped whenever how rows are encoded (jsonRows, finiteJSON) or how entries are laid out
// changes: entries written otherwise are misses. The DuckDB driver's version goes with it, since a new
// DuckDB may name types or render values differently.
const cacheFormat = "1"

// encoding identifies this server's result encoding, recorded in each entry.
var encoding = sync.OnceValue(func() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, m := range info.Deps {
			if m.Path == "github.com/duckdb/duckdb-go/v2" {
				return cacheFormat + "/" + m.Version
			}
		}
	}
	return cacheFormat
})

// cacheMeta is an entry's first line. Rows follow, one JSON array a line, then a cacheEnd line.
type cacheMeta struct {
	Encoding string    `json:"encoding"`
	Version  string    `json:"version"`
	Columns  []string  `json:"columns"`
	Types    []string  `json:"types"`
	RanAt    time.Time `json:"ranAt"`
}

type cacheEnd struct {
	Rows      int64 `json:"rows"`
	Truncated bool  `json:"truncated"`
}

// resultCache keeps entries under dir(workspace)/results.
type resultCache struct {
	dir func(workspaceID int64) string
}

func (c resultCache) path(workspaceID int64, key string) string {
	return filepath.Join(c.dir(workspaceID), "results", key+".jsonl")
}

// cacheKey identifies a run's result: the SQL, the parameter values it may use (any whose name
// appears in it: a notebook sends all its values with every query) and the row limit.
func cacheKey(sql string, params map[string]string, limit int64) string {
	h := sha256.New()
	h.Write([]byte(sql))
	h.Write([]byte{0})
	h.Write([]byte(strconv.FormatInt(limit, 10)))
	names := make([]string, 0, len(params))
	for name := range params {
		if strings.Contains(sql, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		h.Write([]byte{0})
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write([]byte(params[name]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// replay streams the entry for key into sink if it was computed at data version version.
// apperr.NotFound when there is none.
func (c resultCache) replay(ctx context.Context, workspaceID int64, key, version, queryID string, sink ResultSink) (Outcome, error) {
	path := c.path(workspaceID, key)
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Outcome{}, errNoCachedResult
	}
	if err != nil {
		return Outcome{}, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 64<<10)
	line, err := readLine(r)
	if err != nil {
		return Outcome{}, errNoCachedResult
	}
	var meta cacheMeta
	if json.Unmarshal([]byte(line), &meta) != nil || meta.Version != version || meta.Encoding != encoding() {
		// Computed from data that has changed since, or encoded by another server version: never served again.
		_ = os.Remove(path)
		return Outcome{}, errNoCachedResult
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now) // recently used: pruned last

	if err := sink.Header(queryID, meta.Columns, meta.Types); err != nil {
		return Outcome{}, err
	}
	out := Outcome{CachedAt: null.TimeFrom(meta.RanAt)}
	batch := make([]string, 0, batchRows)
	for {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		line, err := readLine(r)
		if err != nil {
			// Entries are renamed into place whole, so this is damage: report it, don't serve it again.
			_ = os.Remove(path)
			return out, errors.New("the cached result is incomplete; run the query again")
		}
		if len(line) > 0 && line[0] == '{' {
			var end cacheEnd
			if err := json.Unmarshal([]byte(line), &end); err != nil {
				_ = os.Remove(path)
				return out, err
			}
			out.Rows, out.Truncated = end.Rows, end.Truncated
			if len(batch) > 0 {
				if err := sink.Rows(batch); err != nil {
					return out, err
				}
			}
			return out, nil
		}
		batch = append(batch, line)
		if len(batch) == batchRows {
			if err := sink.Rows(batch); err != nil {
				return out, err
			}
			batch = batch[:0]
		}
	}
}

var errNoCachedResult = apperr.NotFound("No cached result: run the query")

// readLine is the next line without its newline; a last line without one is an error (cut short).
func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			return "", io.ErrUnexpectedEOF
		}
		return "", err
	}
	return line[:len(line)-1], nil
}

// recorder copies a streamed result into a new entry while passing it on to the sink.
type recorder struct {
	cache       resultCache
	workspaceID int64
	key         string
	version     string
	ranAt       time.Time

	sink ResultSink
	tmp  *os.File
	w    *bufio.Writer
	size int64
	// Given up: too big, or the file failed. The run itself goes on.
	off bool
}

func (c resultCache) record(workspaceID int64, key, version string, sink ResultSink) *recorder {
	return &recorder{cache: c, workspaceID: workspaceID, key: key, version: version, ranAt: time.Now(), sink: sink}
}

func (r *recorder) Header(queryID string, columns, types []string) error {
	if err := r.sink.Header(queryID, columns, types); err != nil {
		return err
	}
	dir := filepath.Dir(r.cache.path(r.workspaceID, r.key))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.off = true
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		r.off = true
		return nil
	}
	r.tmp, r.w = tmp, bufio.NewWriterSize(tmp, 64<<10)
	meta, _ := json.Marshal(cacheMeta{Encoding: encoding(), Version: r.version, Columns: columns, Types: types, RanAt: r.ranAt})
	r.write(string(meta))
	return nil
}

func (r *recorder) Rows(rows []string) error {
	// Written before the sink sees them: the batch is only valid during the call.
	for _, row := range rows {
		if r.off {
			break
		}
		if strings.IndexByte(row, '\n') >= 0 { // never from DuckDB's JSON, but a line is a row
			r.off = true
			break
		}
		r.write(row)
	}
	return r.sink.Rows(rows)
}

func (r *recorder) write(line string) {
	if r.off || r.w == nil {
		return
	}
	r.size += int64(len(line)) + 1
	if r.size > cacheEntryMax {
		r.off = true
		return
	}
	if _, err := r.w.WriteString(line); err != nil {
		r.off = true
		return
	}
	if err := r.w.WriteByte('\n'); err != nil {
		r.off = true
	}
}

// commit puts the entry in place once the run completed (out is how it ended), replacing an older one
// of the same key, then prunes the workspace's entries.
func (r *recorder) commit(out Outcome) {
	if r.off || r.w == nil || out.Failed {
		return
	}
	end, _ := json.Marshal(cacheEnd{Rows: out.Rows, Truncated: out.Truncated})
	r.write(string(end))
	if r.off || r.w.Flush() != nil || r.tmp.Close() != nil {
		r.off = true
		return
	}
	path := r.cache.path(r.workspaceID, r.key)
	if os.Rename(r.tmp.Name(), path) != nil {
		r.off = true
		return
	}
	r.tmp = nil
	r.cache.prune(r.workspaceID)
}

// discard removes what wasn't committed.
func (r *recorder) discard() {
	if r.tmp != nil {
		_ = r.tmp.Close()
		_ = os.Remove(r.tmp.Name())
	}
}

// prune deletes the least recently used entries past cacheWorkspaceMax.
func (c resultCache) prune(workspaceID int64) {
	dir := filepath.Join(c.dir(workspaceID), "results")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type file struct {
		path string
		size int64
		used time.Time
	}
	var files []file
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		files = append(files, file{filepath.Join(dir, e.Name()), info.Size(), info.ModTime()})
		total += info.Size()
	}
	if total <= cacheWorkspaceMax {
		return
	}
	slices.SortFunc(files, func(a, b file) int { return a.used.Compare(b.used) })
	for _, f := range files {
		if total <= cacheWorkspaceMax {
			return
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}
