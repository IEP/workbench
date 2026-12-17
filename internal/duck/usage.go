package duck

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/guregu/null/v6"
)

// Usage is what a workspace takes on disk, by part, and the memory its database holds.
type Usage struct {
	// The database file and its write-ahead log.
	DatabaseBytes int64
	// Uploads waiting to be imported, remote data being imported, export files.
	FilesBytes int64
	// Query state spilled to disk while a query runs.
	TempBytes int64
	// Anything else in the workspace's directory.
	OtherBytes int64
	// Memory the database holds now; unset when it isn't open (it isn't opened just to measure).
	MemoryBytes null.Int
	// The most memory the database may hold (the server's DuckDB memory limit).
	MemoryLimitBytes int64
}

// TotalBytes is the disk use of every part.
func (u Usage) TotalBytes() int64 {
	return u.DatabaseBytes + u.FilesBytes + u.TempBytes + u.OtherBytes
}

// Usage measures a workspace's directory. A workspace whose database was never opened has nothing on
// disk yet.
func (e *Engine) Usage(ctx context.Context, workspaceID int64) (Usage, error) {
	u := Usage{MemoryLimitBytes: e.cfg.MemoryLimitBytes}
	dir := e.Dir(workspaceID)
	db := filepath.Base(e.databasePath(workspaceID))
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// The directory doesn't exist yet, or a file went away while walking (a finished import,
			// a temp file dropped by a query): it takes no room.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		size := info.Size()
		switch top, _, _ := strings.Cut(filepath.ToSlash(rel), "/"); top {
		case db, db + ".wal":
			u.DatabaseBytes += size
		case "files":
			u.FilesBytes += size
		case "tmp":
			u.TempBytes += size
		default:
			u.OtherBytes += size
		}
		return nil
	})
	if err != nil {
		return Usage{}, err
	}
	if !e.isOpen(workspaceID) {
		return u, nil
	}
	err = e.Session(ctx, workspaceID, Trusted, func(ctx context.Context, s *Session) error {
		var n int64
		if err := s.QueryRow(ctx, "SELECT coalesce(sum(memory_usage_bytes), 0)::BIGINT FROM duckdb_memory()", nil, &n); err != nil {
			return err
		}
		u.MemoryBytes = null.IntFrom(n)
		return nil
	})
	return u, err
}

// isOpen says whether the workspace's database is open now.
func (e *Engine) isOpen(workspaceID int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.open[workspaceID]
	return ok
}
