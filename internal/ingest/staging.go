package ingest

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

// Staging holds uploaded and downloaded files between preview and commit, and the files an import
// exchanges with the workspace database, in <workspace files>/staging: the only directory the
// workspace's DuckDB may read. Abandoned drafts and their files are removed when they expire.
type Staging struct {
	engine *duck.Engine
	ttl    time.Duration
}

// NewStaging keeps staged files in each workspace's files directory, drafts for imports.draft_ttl.
func NewStaging(cfg *config.Config, engine *duck.Engine) *Staging {
	return &Staging{engine: engine, ttl: cfg.Imports.DraftTTL}
}

// Dir is the workspace's staging directory. Paths are built from Engine.FilesDir as is: the database's
// allowed directory was set from that exact string.
func (s *Staging) Dir(workspaceID int64) string {
	return filepath.Join(s.engine.FilesDir(workspaceID), "staging")
}

// Staged is a file in staging under a fresh id.
type Staged struct {
	ID   string
	Path string
	Size int64
}

// Reserve is a fresh name in the workspace's staging directory, with ext ("part" for a file still
// being written); the file isn't created.
func (s *Staging) Reserve(workspaceID int64, ext string) (Staged, error) {
	dir := s.Dir(workspaceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Staged{}, fmt.Errorf("create staging dir: %w", err)
	}
	id := newID()
	return Staged{ID: id, Path: filepath.Join(dir, id+"."+ext)}, nil
}

// Write streams r into a new staged file of the workspace, refusing more than limit bytes (limit < 0:
// no limit). The file is removed when anything fails.
func (s *Staging) Write(workspaceID int64, r io.Reader, limit int64) (Staged, error) {
	st, err := s.Reserve(workspaceID, "part")
	if err != nil {
		return Staged{}, err
	}
	f, err := os.OpenFile(st.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Staged{}, fmt.Errorf("stage upload: %w", err)
	}
	src := r
	if limit >= 0 {
		src = io.LimitReader(r, limit+1)
	}
	n, err := io.Copy(f, src)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && limit >= 0 && n > limit {
		err = apperr.TooLarge("The file is larger than %s, the most this server accepts.", mib(limit))
	}
	if err != nil {
		_ = os.Remove(st.Path)
		if _, ok := apperr.As(err); ok {
			return Staged{}, err
		}
		return Staged{}, fmt.Errorf("stage upload: %w", err)
	}
	st.Size = n
	return st, nil
}

// Settle gives a staged file the extension of its format.
func (s *Staging) Settle(st Staged, f Format) (Staged, error) {
	target := filepath.Join(filepath.Dir(st.Path), st.ID+"."+f.Extension())
	if err := os.Rename(st.Path, target); err != nil {
		_ = os.Remove(st.Path)
		return Staged{}, fmt.Errorf("stage upload: %w", err)
	}
	st.Path = target
	return st, nil
}

// Discard removes a staged file that never became a draft, on a best-effort basis (cleanup after a
// failure; expiry can't find a file without a draft).
func (s *Staging) Discard(st Staged) { _ = os.Remove(st.Path) }

// Path is a draft's staged file, refused when it isn't in its workspace's staging directory.
func (s *Staging) Path(d entities.ImportDraft) (string, error) {
	dir := s.Dir(d.WorkspaceID)
	p := filepath.Clean(d.StagedPath.String)
	rel, err := filepath.Rel(dir, p)
	if !d.StagedPath.Valid || err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		strings.ContainsRune(rel, filepath.Separator) {
		return "", errors.New("draft file outside staging")
	}
	return p, nil
}

// Expiry is when a draft touched now expires.
func (s *Staging) Expiry() time.Time { return entities.Now().Add(s.ttl) }

// Delete removes a draft's staged file, if it has one; failures are only reported.
func (s *Staging) Delete(d entities.ImportDraft) error {
	if !d.StagedPath.Valid {
		return nil // remote drafts have no file
	}
	p, err := s.Path(d)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// newID is a random (version 4) UUID.
func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// mib formats a byte count in whole MiB.
func mib(n int64) string { return strconv.FormatInt(n>>20, 10) + " MiB" }
