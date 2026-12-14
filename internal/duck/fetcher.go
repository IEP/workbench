package duck

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"

	duckdb "github.com/duckdb/duckdb-go/v2"
)

// The bundled extensions remote imports load, by DuckDB name.
const (
	ExtHTTPFS   = "httpfs"
	ExtPostgres = "postgres_scanner"
	ExtMySQL    = "mysql_scanner"
)

// Fetcher is a short-lived in-memory DuckDB instance that reads one remote source (S3, PostgreSQL,
// MySQL) for an import. Unlike workspace databases it may use the network and the bundled extensions,
// so it runs only SQL the server builds from a checked source description, never SQL a person wrote,
// and holds only the one connection's secrets. Close it when done.
type Fetcher struct {
	connector *duckdb.Connector
	db        *sql.DB
}

// Fetcher opens a fetcher with the named bundled extensions loaded. A missing extension is reported as
// unavailable: this build (or the configured extension directory) doesn't include it.
func (e *Engine) Fetcher(ctx context.Context, extensions ...string) (*Fetcher, error) {
	paths := make([]string, len(extensions))
	for i, ext := range extensions {
		p, err := e.extensionPath(ext)
		if err != nil {
			return nil, err
		}
		paths[i] = p
	}
	opts := url.Values{}
	opts.Set("memory_limit", strconv.FormatInt(max(e.cfg.MemoryLimitBytes/1024, 1024), 10)+"KiB")
	if e.cfg.Threads > 0 {
		opts.Set("threads", strconv.Itoa(e.cfg.Threads))
	}
	for _, off := range []string{
		"autoinstall_known_extensions", "autoload_known_extensions", "allow_community_extensions",
		// Only the secrets this fetcher creates, never ones stored on the server's disk.
		"allow_persistent_secrets",
	} {
		opts.Set(off, "false")
	}
	connector, err := duckdb.NewConnector("?"+opts.Encode(), nil)
	if err != nil {
		return nil, wrap(ctx, err)
	}
	db := sql.OpenDB(connector)
	// One connection: secrets and attached databases belong to the session that made them.
	db.SetMaxOpenConns(1)
	f := &Fetcher{connector: connector, db: db}
	for _, p := range paths {
		if _, err := db.ExecContext(ctx, "LOAD "+String(p)); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("load %s: %w", filepath.Base(p), wrap(ctx, err))
		}
	}
	return f, nil
}

// Exec runs server-built SQL for its effect.
func (f *Fetcher) Exec(ctx context.Context, sqlText string, args ...any) error {
	_, err := f.db.ExecContext(ctx, sqlText, args...)
	return wrap(ctx, err)
}

// Query runs server-built SQL and returns its whole result.
func (f *Fetcher) Query(ctx context.Context, sqlText string, args ...any) (*sql.Rows, error) {
	rows, err := f.db.QueryContext(ctx, sqlText, args...)
	return rows, wrap(ctx, err)
}

// Close drops the instance with its secrets.
func (f *Fetcher) Close() error { return errors.Join(f.db.Close(), f.connector.Close()) }
