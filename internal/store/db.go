// Package store keeps the workbench's metadata in SQLite and implements the domain repositories.
// Generated query code lives in sqlcdb; its row types never leave this package.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "modernc.org/sqlite" // database/sql driver "sqlite"

	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
	"github.com/IEP/workbench/internal/tx"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DB is the metadata database.
type DB struct {
	sql *sql.DB
	tx  *tx.Manager
}

// Open opens (creating if needed) the database file and brings its schema up to date.
//
// Every connection gets foreign keys (the schema relies on cascades), WAL (readers don't wait for the
// writer) and a busy timeout; transactions take the write lock when they begin, so two writers queue
// instead of failing when one upgrades a read lock.
func Open(ctx context.Context, path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	q := url.Values{}
	for _, p := range []string{"foreign_keys(1)", "journal_mode(WAL)", "busy_timeout(10000)", "synchronous(NORMAL)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	q.Set("_time_format", "sqlite")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	db.SetMaxOpenConns(8)
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	return &DB{sql: db, tx: tx.New(db)}, nil
}

// Close closes the database; repositories on it stop working.
func (d *DB) Close() error { return d.sql.Close() }

// migrate applies the embedded migrations not applied yet, each in its own transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migration (version TEXT PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		return fmt.Errorf("migrations table: %w", err)
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	slices.Sort(names)
	for _, name := range names {
		version := strings.TrimSuffix(filepath.Base(name), ".sql")
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migration WHERE version = ?`, version).Scan(&n); err != nil {
			return fmt.Errorf("migration %s: %w", version, err)
		}
		if n > 0 {
			continue
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			return fmt.Errorf("migration %s: %w", version, err)
		}
		if err := apply(ctx, db, version, string(body)); err != nil {
			return fmt.Errorf("migration %s: %w", version, err)
		}
	}
	return nil
}

// apply runs one migration and records it, in one transaction. It follows SQLite's procedure for
// schema changes that rebuild tables: foreign keys are off while it runs (dropping a table would
// otherwise cascade into the rows that reference it), and must all hold again before it commits.
func apply(ctx context.Context, db *sql.DB, version, body string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	// Only outside a transaction does this pragma take effect.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys = ON`) }()
	t, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// After a commit this is a no-op returning sql.ErrTxDone.
	defer func() { _ = t.Rollback() }()
	if _, err := t.ExecContext(ctx, body); err != nil {
		return err
	}
	if err := foreignKeysHold(ctx, t); err != nil {
		return err
	}
	if _, err := t.ExecContext(ctx, `INSERT INTO schema_migration (version, applied_at) VALUES (?, ?)`,
		version, entities.Now()); err != nil {
		return fmt.Errorf("record: %w", err)
	}
	return t.Commit()
}

// foreignKeysHold refuses a migration that left rows pointing at rows that don't exist.
func foreignKeysHold(ctx context.Context, t *sql.Tx) error {
	rows, err := t.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		var table string
		var rowID sql.NullInt64
		var parent string
		var fk int64
		if err := rows.Scan(&table, &rowID, &parent, &fk); err != nil {
			return err
		}
		return fmt.Errorf("a row of %s refers to a missing row of %s", table, parent)
	}
	return rows.Err()
}

// queries is the generated query set. It holds no connection: each call is given one by conn, so the
// one value serves the pool and every transaction.
var queries sqlcdb.Queries

// conn is ctx's transaction, or the pool outside one.
func (d *DB) conn(ctx context.Context) tx.Conn { return d.tx.Conn(ctx) }

// Tx is the transaction runner for this database.
func (d *DB) Tx() *tx.Manager { return d.tx }

// notFound turns "no rows" into entities.ErrNotFound.
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return entities.ErrNotFound
	}
	return err
}

// one adapts a single-row query: the mapped value, or ErrNotFound.
func one[R, T any](row R, err error, mapRow func(R) T) (T, error) {
	if err != nil {
		var zero T
		return zero, notFound(err)
	}
	return mapRow(row), nil
}

// all maps every row.
func all[R, T any](rows []R, err error, mapRow func(R) T) ([]T, error) {
	if err != nil {
		return nil, err
	}
	out := make([]T, len(rows))
	for i, r := range rows {
		out[i] = mapRow(r)
	}
	return out, nil
}
