// Package tx runs work in one metadata transaction. The transaction travels in the context: any
// repository given the context passed to the function takes part in it.
package tx

import (
	"context"
	"database/sql"
	"fmt"
)

// Runner is what services depend on to group repository calls.
type Runner interface {
	// Execute runs fn in a transaction, committed when fn returns nil and rolled back otherwise. Nested
	// calls join the outer transaction.
	Execute(ctx context.Context, fn func(ctx context.Context) error) error
}

// Conn is what a query runs on: the pool or the current transaction.
type Conn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Manager implements Runner over a database/sql pool.
type Manager struct {
	db *sql.DB
}

var _ Runner = (*Manager)(nil)

// New returns a Manager whose transactions run on db.
func New(db *sql.DB) *Manager { return &Manager{db: db} }

// key is the context key of the current transaction.
type key struct{}

// Execute implements Runner. A panic in fn rolls the transaction back before it propagates.
func (m *Manager) Execute(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(key{}).(*sql.Tx); ok {
		return fn(ctx)
	}
	t, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	// After a commit this is a no-op returning sql.ErrTxDone.
	defer func() { _ = t.Rollback() }()
	if err := fn(context.WithValue(ctx, key{}, t)); err != nil {
		return err
	}
	if err := t.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// Conn is ctx's transaction, or the pool outside one.
func (m *Manager) Conn(ctx context.Context) Conn {
	if t, ok := ctx.Value(key{}).(*sql.Tx); ok {
		return t
	}
	return m.db
}
