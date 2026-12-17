// Package duck runs the workbench's data in embedded DuckDB: one database per workspace, each locked
// down so the SQL people write can reach that workspace's tables and nothing else.
//
// Isolation, which ClickHouse users and grants enforced before, is enforced here:
//
//   - each workspace is its own DuckDB instance and file (<data_dir>/workspaces/<id>/data.duckdb), so
//     there is no other workspace's table to name;
//   - each instance runs with enable_external_access off and its configuration locked: no files outside
//     the workspace's own files directory (uploads waiting to be imported, export files), no network,
//     no ATTACH of other files, no INSTALL or LOAD, no SET (memory and thread limits stay put);
//   - every statement is checked before it runs (Session): exactly one statement, of a type the
//     session's Access allows;
//   - read-only sessions (viewers, the assistant) also run inside a transaction that is always rolled
//     back. The type check alone isn't enough: a SELECT may hold a data-changing CTE
//     (WITH d AS (DELETE … RETURNING *) SELECT …), and a single statement can't commit.
//
// Remote sources are read by a separate, short-lived instance that runs only SQL the server builds
// (Fetcher), never SQL a person wrote.
package duck

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"
	"golang.org/x/sync/singleflight"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
)

// Engine keeps one DuckDB instance per workspace, opened on first use and closed after IdleClose
// without use. It is safe for concurrent use.
type Engine struct {
	cfg  config.DuckDB
	root string
	log  *slog.Logger

	// Where built-in extensions are unpacked, and the files unpacked so far, by extension name.
	extRoot  string
	extMu    sync.Mutex
	extPaths map[string]string

	group singleflight.Group

	mu      sync.Mutex
	open    map[int64]*instance
	removed map[int64]bool
	closed  bool

	versionMu sync.Mutex
	versions  map[int64]string // data versions read or made so far (DataVersion)

	// Told after a session that may have changed a workspace's data ends (OnDataChange). Replaced
	// whole, never changed in place, so a session reads it without a lock.
	onChange   atomic.Pointer[[]func(workspaceID int64)]
	onChangeMu sync.Mutex

	stop chan struct{}
	done chan struct{}
}

type instance struct {
	connector *duckdb.Connector
	db        *sql.DB
	// Ends when the instance closes, interrupting what still runs on it.
	ctx    context.Context
	cancel context.CancelFunc
	// Sessions using it; the instance is closed only when there are none.
	active   int
	lastUsed time.Time
}

// New is an engine keeping workspace databases under <dataDir>/workspaces. Call Shutdown to close them.
func New(cfg *config.Config, log *slog.Logger) *Engine {
	e := &Engine{
		cfg:      cfg.DuckDB,
		root:     filepath.Join(cfg.DataDir, "workspaces"),
		log:      log,
		extRoot:  filepath.Join(cfg.DataDir, "extensions"),
		extPaths: map[string]string{},
		open:     map[int64]*instance{},
		removed:  map[int64]bool{},
		versions: map[int64]string{},
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go e.closeIdle()
	return e
}

// Dir is the directory of a workspace's database and files.
func (e *Engine) Dir(workspaceID int64) string {
	return filepath.Join(e.root, strconv.FormatInt(workspaceID, 10))
}

// FilesDir is the only directory a workspace's SQL may read or write: uploads waiting to be imported,
// remote data being imported, export files. Everything in it belongs to that workspace.
func (e *Engine) FilesDir(workspaceID int64) string {
	return filepath.Join(e.Dir(workspaceID), "files")
}

func (e *Engine) databasePath(workspaceID int64) string {
	return filepath.Join(e.Dir(workspaceID), "data.duckdb")
}

// acquire returns the workspace's open instance (opening it if needed) for one session; call release
// when the session ends.
func (e *Engine) acquire(ctx context.Context, workspaceID int64) (*instance, func(), error) {
	if inst, ok := e.take(workspaceID); ok {
		return inst, e.releaser(inst), nil
	}
	key := strconv.FormatInt(workspaceID, 10)
	_, err, _ := e.group.Do(key, func() (any, error) {
		e.mu.Lock()
		_, ok := e.open[workspaceID]
		gone := e.removed[workspaceID] || e.closed
		e.mu.Unlock()
		switch {
		case gone:
			return nil, apperr.NotFound("This workspace no longer exists")
		case ok:
			return nil, nil
		}
		// Not tied to the first caller: everyone waiting shares the opened instance.
		inst, err := e.openInstance(context.WithoutCancel(ctx), workspaceID)
		if err != nil {
			return nil, fmt.Errorf("open the database of workspace %d: %w", workspaceID, err)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.removed[workspaceID] || e.closed {
			go func() { _ = inst.close() }()
			return nil, apperr.NotFound("This workspace no longer exists")
		}
		e.open[workspaceID] = inst
		return nil, nil
	})
	if err != nil {
		return nil, nil, err
	}
	inst, ok := e.take(workspaceID)
	if !ok {
		// Closed again between opening and now (removed, or shut down).
		return nil, nil, apperr.NotFound("This workspace no longer exists")
	}
	return inst, e.releaser(inst), nil
}

// take marks an open instance as used by one more session.
func (e *Engine) take(workspaceID int64) (*instance, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	inst, ok := e.open[workspaceID]
	if ok {
		inst.active++
		inst.lastUsed = time.Now()
	}
	return inst, ok
}

func (e *Engine) releaser(inst *instance) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			e.mu.Lock()
			inst.active--
			inst.lastUsed = time.Now()
			e.mu.Unlock()
		})
	}
}

// openInstance opens a workspace's database and locks it down.
func (e *Engine) openInstance(ctx context.Context, workspaceID int64) (*instance, error) {
	files := e.FilesDir(workspaceID)
	tmp := filepath.Join(e.Dir(workspaceID), "tmp")
	for _, d := range []string{files, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	opts := url.Values{}
	opts.Set("memory_limit", strconv.FormatInt(max(e.cfg.MemoryLimitBytes/1024, 1024), 10)+"KiB")
	if e.cfg.Threads > 0 {
		opts.Set("threads", strconv.Itoa(e.cfg.Threads))
	}
	opts.Set("temp_directory", tmp)
	for _, off := range []string{
		"autoinstall_known_extensions", "autoload_known_extensions", "allow_community_extensions",
		"allow_persistent_secrets",
	} {
		opts.Set(off, "false")
	}
	connector, err := duckdb.NewConnector(e.databasePath(workspaceID)+"?"+opts.Encode(), nil)
	if err != nil {
		return nil, wrap(ctx, err)
	}
	db := sql.OpenDB(connector)
	// The lockdown is global to the instance; once locked, nothing (the server included) can change it.
	// allowed_directories can't be given when opening, so it's set before the lock.
	lockdown := []string{
		"SET GLOBAL allowed_directories = [" + String(files+string(filepath.Separator)) + "]",
		"SET GLOBAL enable_external_access = false",
		"SET GLOBAL lock_configuration = true",
	}
	for _, stmt := range lockdown {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			_ = db.Close()
			_ = connector.Close()
			return nil, fmt.Errorf("lock down: %w", wrap(ctx, err))
		}
	}
	ictx, cancel := context.WithCancel(context.Background())
	return &instance{connector: connector, db: db, ctx: ictx, cancel: cancel, lastUsed: time.Now()}, nil
}

// close interrupts what still runs on the instance and closes it.
func (i *instance) close() error {
	i.cancel()
	return errors.Join(i.db.Close(), i.connector.Close())
}

// Remove closes a workspace's database and deletes it with its files. It can't be opened again.
func (e *Engine) Remove(workspaceID int64) error {
	e.mu.Lock()
	inst := e.open[workspaceID]
	delete(e.open, workspaceID)
	e.removed[workspaceID] = true
	e.mu.Unlock()
	e.versionMu.Lock()
	delete(e.versions, workspaceID)
	e.versionMu.Unlock()
	var err error
	if inst != nil {
		err = inst.close()
	}
	return errors.Join(err, os.RemoveAll(e.Dir(workspaceID)))
}

// Forget closes a workspace's database if it is open, keeping its files. A workspace whose creation
// failed is removed instead (Remove).
func (e *Engine) Forget(workspaceID int64) error {
	e.mu.Lock()
	inst := e.open[workspaceID]
	if inst != nil && inst.active > 0 {
		e.mu.Unlock()
		return nil
	}
	delete(e.open, workspaceID)
	e.mu.Unlock()
	if inst == nil {
		return nil
	}
	return inst.close()
}

// closeIdle closes databases nobody used for IdleClose, until Shutdown.
func (e *Engine) closeIdle() {
	defer close(e.done)
	if e.cfg.IdleClose <= 0 {
		<-e.stop
		return
	}
	tick := time.NewTicker(min(e.cfg.IdleClose/2, time.Minute))
	defer tick.Stop()
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
		}
		var idle []*instance
		e.mu.Lock()
		for id, inst := range e.open {
			if inst.active == 0 && time.Since(inst.lastUsed) >= e.cfg.IdleClose {
				idle = append(idle, inst)
				delete(e.open, id)
			}
		}
		e.mu.Unlock()
		for _, inst := range idle {
			if err := inst.close(); err != nil {
				e.log.Warn("close an idle workspace database", "err", err)
			}
		}
	}
}

// Shutdown closes every database, interrupting the queries still running.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	all := make([]*instance, 0, len(e.open))
	for id, inst := range e.open {
		all = append(all, inst)
		delete(e.open, id)
	}
	e.mu.Unlock()
	close(e.stop)
	var errs []error
	for _, inst := range all {
		errs = append(errs, inst.close())
	}
	select {
	case <-e.done:
	case <-ctx.Done():
		errs = append(errs, ctx.Err())
	}
	return errors.Join(errs...)
}
