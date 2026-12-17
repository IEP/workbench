package duck

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	duckdb "github.com/duckdb/duckdb-go/v2"
)

// A workspace's data version is a token that changes after every session that may have changed its
// data (tables, views, macros), so something computed from the data can tell whether it still holds.
// It is kept in a file next to the database so it outlives restarts. It changes before a session's
// first write and again after the session ends, once its writes are committed: a reader that sees the
// final version also sees the new data, and nothing is served from the old version while it changes.
// Misses are fine (a write that changed nothing still bumps it); a stale version is not.

func (e *Engine) versionPath(workspaceID int64) string {
	return filepath.Join(e.Dir(workspaceID), "data-version")
}

// DataVersion is the workspace's current data version.
func (e *Engine) DataVersion(workspaceID int64) (string, error) {
	e.versionMu.Lock()
	defer e.versionMu.Unlock()
	if v, ok := e.versions[workspaceID]; ok {
		return v, nil
	}
	b, err := os.ReadFile(e.versionPath(workspaceID))
	if err == nil && len(strings.TrimSpace(string(b))) > 0 {
		v := strings.TrimSpace(string(b))
		e.versions[workspaceID] = v
		return v, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return e.newVersionLocked(workspaceID)
}

// bumpVersion gives the workspace a new data version. On failure to save it the version is forgotten,
// so the next DataVersion starts a new one rather than trusting the stale file.
func (e *Engine) bumpVersion(workspaceID int64) {
	e.versionMu.Lock()
	defer e.versionMu.Unlock()
	if _, err := e.newVersionLocked(workspaceID); err != nil {
		e.log.Warn("save the data version", "workspace", workspaceID, "err", err)
	}
}

func (e *Engine) newVersionLocked(workspaceID int64) (string, error) {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	v := hex.EncodeToString(b)
	// Known in memory first: even if the file can't be written, this process won't serve stale results.
	e.versions[workspaceID] = v
	path := e.versionPath(workspaceID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return v, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(v), 0o600); err != nil {
		return v, err
	}
	return v, os.Rename(tmp, path)
}

// dmlWord finds a data-changing keyword. A SELECT may hold one in a CTE (WITH d AS (DELETE … RETURNING
// *) SELECT …); it may also just be a word in a string, which costs only a needless version change.
var dmlWord = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE)\b`)

// mayWrite says whether running a statement of type t may change the workspace's data.
func mayWrite(t duckdb.StmtType, sqlText string) bool {
	switch t {
	case duckdb.STATEMENT_TYPE_SELECT:
		return dmlWord.MatchString(sqlText)
	case duckdb.STATEMENT_TYPE_EXPLAIN, duckdb.STATEMENT_TYPE_PRAGMA, duckdb.STATEMENT_TYPE_TRANSACTION,
		duckdb.STATEMENT_TYPE_ANALYZE, duckdb.STATEMENT_TYPE_SET, duckdb.STATEMENT_TYPE_VARIABLE_SET:
		return false
	}
	return true
}

// OnDataChange has fn called after each session that may have changed a workspace's data has ended,
// its writes committed: whatever its SQL was and whoever ran it. Misses are as for DataVersion: a write
// that changed nothing still counts. Every fn given is called, in the order given; fn must not block.
func (e *Engine) OnDataChange(fn func(workspaceID int64)) {
	e.onChangeMu.Lock()
	defer e.onChangeMu.Unlock()
	var fns []func(int64)
	if old := e.onChange.Load(); old != nil {
		fns = append(fns, *old...)
	}
	fns = append(fns, fn)
	e.onChange.Store(&fns)
}
