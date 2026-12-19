package duck

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	m "github.com/duckdb/duckdb-go-bindings"
	duckdb "github.com/duckdb/duckdb-go/v2"

	"github.com/IEP/workbench/internal/apperr"
)

// Access is what a session's statements may do.
type Access int

const (
	// ReadOnly runs SELECT only, inside a transaction that is always rolled back: viewers, the
	// assistant, previews.
	ReadOnly Access = iota + 1
	// ReadWrite is an editor's SQL: reading and changing the workspace's tables, views and macros, never
	// the engine (no ATTACH, COPY, SET, LOAD, PRAGMA, transactions…).
	ReadWrite
	// Trusted is SQL the server builds itself (imports, exports, catalog lookups). Still one statement
	// at a time; the instance's lockdown still applies.
	Trusted
)

// allowed says whether a statement of type t may run in a session with access a. EXPLAIN is the
// server's alone (Session.Explain): EXPLAIN ANALYZE runs the statement it wraps, whose own type
// would go unchecked.
func (a Access) allowed(t duckdb.StmtType) bool {
	switch t {
	case duckdb.STATEMENT_TYPE_SELECT:
		return true
	case duckdb.STATEMENT_TYPE_INSERT, duckdb.STATEMENT_TYPE_UPDATE, duckdb.STATEMENT_TYPE_DELETE,
		duckdb.STATEMENT_TYPE_CREATE, duckdb.STATEMENT_TYPE_CREATE_FUNC, duckdb.STATEMENT_TYPE_ALTER,
		duckdb.STATEMENT_TYPE_DROP, duckdb.STATEMENT_TYPE_ANALYZE:
		return a >= ReadWrite
	case duckdb.STATEMENT_TYPE_MULTI, duckdb.STATEMENT_TYPE_INVALID:
		return false
	}
	return a == Trusted
}

// Params are named query parameters, given to Query, Exec and Stream among their arguments: each
// value binds to the statement's $name of the same name. Values the statement doesn't use are
// ignored, so a notebook's values can go with every query of it.
type Params map[string]string

// Session is one connection of a workspace's database, for the duration of Engine.Session.
type Session struct {
	conn   *sql.Conn
	access Access
	// Called before a statement that may change data runs; nil where that doesn't count (CopyQuery's
	// COPY TO, Explain).
	wrote func()
	// Files is the workspace's files directory (Engine.FilesDir).
	Files string
}

// Session runs fn with a connection of the workspace's database. A ReadOnly session's work is rolled
// back at the end. Sessions other than Trusted get a connection nobody uses after them, so whatever
// session state their SQL left (temporary tables, prepared statements) goes with it.
func (e *Engine) Session(ctx context.Context, workspaceID int64, access Access, fn func(ctx context.Context, s *Session) error) error {
	inst, release, err := e.acquire(ctx, workspaceID)
	if err != nil {
		return err
	}
	defer release()
	// The session also ends when the instance closes (workspace removed, server stopping).
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(inst.ctx, cancel)
	defer stop()

	conn, err := inst.db.Conn(ctx)
	if err != nil {
		return wrap(ctx, err)
	}
	defer func() { _ = conn.Close() }()
	if access != Trusted {
		// Discard the connection instead of returning it to the pool.
		defer func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }()
	}
	if access == ReadOnly {
		if _, err := conn.ExecContext(ctx, "BEGIN TRANSACTION"); err != nil {
			return wrap(ctx, err)
		}
		defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK") }()
	}
	if access == ReadOnly {
		return fn(ctx, &Session{conn: conn, access: access, Files: e.FilesDir(workspaceID)})
	}
	// The data version changes before the first write, so nothing kept earlier is served while the
	// session changes data (or after a crash in the middle), and again once the session is over, its
	// writes committed, so nothing kept from the data in between is served either (DataVersion).
	wrote := false
	defer func() {
		if wrote {
			e.bumpVersion(workspaceID)
			if fns := e.onChange.Load(); fns != nil {
				for _, fn := range *fns {
					fn(workspaceID)
				}
			}
		}
	}()
	firstWrite := func() {
		if !wrote {
			wrote = true
			e.bumpVersion(workspaceID)
		}
	}
	return fn(ctx, &Session{conn: conn, access: access, Files: e.FilesDir(workspaceID), wrote: firstWrite})
}

// ran notes that a checked statement is about to run, for the data version.
func (s *Session) ran(st statement, sqlText string) {
	if s.wrote != nil && mayWrite(st.Type, sqlText) {
		s.wrote()
	}
}

// statement is what Check learns about a statement.
type statement struct {
	Type   duckdb.StmtType
	Params []string
}

// check refuses anything but one statement of a type the session allows. Preparing parses and binds
// only: nothing runs here, and several statements are refused before any of them runs.
func (s *Session) check(sqlText string) (statement, error) {
	var st statement
	err := s.conn.Raw(func(dc any) error {
		c, ok := dc.(*duckdb.Conn)
		if !ok {
			return errors.New("not a DuckDB connection")
		}
		// Prepare without a context refuses more than one statement; PrepareContext would run all but
		// the last.
		ps, err := c.Prepare(sqlText) //nolint:staticcheck // the context-free Prepare is the one that refuses several statements
		if err != nil {
			return err
		}
		defer func() { _ = ps.Close() }()
		stmt := ps.(*duckdb.Stmt)
		if st.Type, err = stmt.StatementType(); err != nil {
			return err
		}
		for i := 1; i <= stmt.NumInput(); i++ {
			name, err := stmt.ParamName(i)
			if err != nil {
				return err
			}
			st.Params = append(st.Params, name)
		}
		return nil
	})
	if err != nil {
		return statement{}, refused(err)
	}
	if !s.access.allowed(st.Type) {
		return statement{}, apperr.Forbidden("%s", s.access.refusal(st.Type))
	}
	return st, nil
}

func (a Access) refusal(t duckdb.StmtType) string {
	if a == ReadOnly {
		return "Viewers can only run SELECT queries"
	}
	if t == duckdb.STATEMENT_TYPE_MULTI {
		return "Run one statement at a time"
	}
	return "This kind of statement isn't allowed here (ATTACH, COPY, SET, LOAD, PRAGMA and transactions are managed by the workbench)"
}

// refused turns a preparing failure into what the caller sees.
func refused(err error) error {
	if errors.Is(err, errMultiple) || containsMultiple(err) {
		return apperr.Invalid("Run one statement at a time")
	}
	return wrap(context.Background(), err)
}

var errMultiple = errors.New("several statements")

// containsMultiple recognizes the driver's refusal to prepare several statements.
func containsMultiple(err error) bool {
	return strings.Contains(err.Error(), "multi-statement")
}

// bind turns the arguments of Query, Exec and Stream into driver arguments: Params expand into the
// named values the statement uses.
func bind(st statement, args []any) []any {
	var out []any
	for _, a := range args {
		p, ok := a.(Params)
		if !ok {
			out = append(out, a)
			continue
		}
		for _, name := range st.Params {
			if v, ok := p[name]; ok {
				out = append(out, sql.Named(name, v))
			}
		}
	}
	return out
}

// Query runs one checked statement and returns its whole result (for small results; Stream streams).
func (s *Session) Query(ctx context.Context, sqlText string, args ...any) (*sql.Rows, error) {
	st, err := s.check(sqlText)
	if err != nil {
		return nil, err
	}
	s.ran(st, sqlText)
	rows, err := s.conn.QueryContext(ctx, sqlText, bind(st, args)...)
	return rows, wrap(ctx, err)
}

// QueryRow runs one checked statement and scans its first row into dest.
func (s *Session) QueryRow(ctx context.Context, sqlText string, args []any, dest ...any) error {
	rows, err := s.Query(ctx, sqlText, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return wrap(ctx, err)
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(dest...); err != nil {
		return wrap(ctx, err)
	}
	return wrap(ctx, rows.Close())
}

// Exec runs one checked statement for its effect.
func (s *Session) Exec(ctx context.Context, sqlText string, args ...any) (int64, error) {
	st, err := s.check(sqlText)
	if err != nil {
		return 0, err
	}
	s.ran(st, sqlText)
	res, err := s.conn.ExecContext(ctx, sqlText, bind(st, args)...)
	if err != nil {
		return 0, wrap(ctx, err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Stream runs one checked statement whose result is a single VARCHAR column and calls row with each
// value as DuckDB streams them, until row returns false or the result ends. Rows reach row while the
// query still runs, and stopping early stops the query. Only Params arguments are supported.
func (s *Session) Stream(ctx context.Context, sqlText string, params Params, row func(value string) bool) error {
	st, err := s.check(sqlText)
	if err != nil {
		return err
	}
	s.ran(st, sqlText)
	err = s.conn.Raw(func(dc any) error {
		return duckdb.WithNativeConnection(dc.(driver.Conn), func(c m.Connection) error {
			return streamNative(ctx, c, sqlText, st, params, row)
		})
	})
	return wrap(ctx, err)
}

// streamNative runs the statement with DuckDB's streaming API, which database/sql doesn't use (it
// fetches whole results). Each chunk (up to 2048 rows) is read and released before the next is fetched.
func streamNative(ctx context.Context, c m.Connection, sqlText string, st statement, params Params, row func(string) bool) error {
	var ex m.ExtractedStatements
	n := m.ExtractStatements(c, sqlText, &ex)
	defer m.DestroyExtracted(&ex)
	if n != 1 {
		if msg := m.ExtractStatementsError(ex); msg != "" {
			return newError(msg, false)
		}
		return errMultiple
	}
	var ps m.PreparedStatement
	defer m.DestroyPrepare(&ps)
	if m.PrepareExtractedStatement(c, ex, 0, &ps) == m.StateError {
		return newError(m.PrepareError(ps), false)
	}
	if got := duckdb.StmtType(m.PreparedStatementType(ps)); got != st.Type {
		return fmt.Errorf("statement type changed between checks: %v != %v", got, st.Type)
	}
	for _, name := range st.Params {
		v, ok := params[name]
		if !ok {
			continue
		}
		var idx m.IdxT
		if m.BindParameterIndex(ps, &idx, name) == m.StateError || m.BindVarchar(ps, idx, v) == m.StateError {
			return newError(m.PrepareError(ps), false)
		}
	}
	var pending m.PendingResult
	defer m.DestroyPending(&pending)
	if m.PendingPreparedStreaming(ps, &pending) == m.StateError {
		return newError(m.PendingError(pending), false)
	}
	stop := interruptOnDone(ctx, c)
	defer stop()
	var res m.Result
	defer m.DestroyResult(&res)
	if m.ExecutePending(pending, &res) == m.StateError {
		return resultError(&res)
	}
	if m.ColumnCount(&res) != 1 || m.ColumnType(&res, 0) != m.TypeVarchar {
		return errors.New("a streamed result must be one VARCHAR column")
	}
	stringSize := unsafe.Sizeof(m.StringT{})
	for {
		chunk := m.FetchChunk(res)
		if chunk.Ptr == nil {
			if msg := m.ResultError(&res); msg != "" {
				return resultError(&res)
			}
			return ctx.Err()
		}
		size := m.DataChunkGetSize(chunk)
		vec := m.DataChunkGetVector(chunk, 0)
		data, valid := m.VectorGetData(vec), m.VectorGetValidity(vec)
		more := true
		for i := m.IdxT(0); i < size && more; i++ {
			if valid != nil && !m.ValidityRowIsValid(valid, i) {
				more = row("null")
				continue
			}
			more = row(m.StringTData((*m.StringT)(unsafe.Add(data, uintptr(i)*stringSize))))
		}
		m.DestroyDataChunk(&chunk)
		if !more {
			return nil
		}
	}
}

// interruptOnDone interrupts the connection's running query when ctx ends, until stop is called. stop
// returns only once no interrupt can happen any more: an interrupt arriving after the statement
// finished would hit whatever the connection runs next, or a connection already closed.
func interruptOnDone(ctx context.Context, c m.Connection) (stop func()) {
	var mu sync.Mutex
	done := false
	exited := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-ctx.Done():
			mu.Lock()
			if !done {
				m.Interrupt(c)
			}
			mu.Unlock()
		case <-finished:
		}
	}()
	return func() {
		mu.Lock()
		done = true
		mu.Unlock()
		close(finished)
		<-exited
	}
}

func resultError(res *m.Result) error {
	return newError(m.ResultError(res), m.ResultErrorType(res) == m.ErrorTypeOutOfMemory)
}

// IsQuery checks a statement for the session and reports whether it is a query (a SELECT, whose rows
// are its result) rather than a statement run for its effect. Nothing runs.
func (s *Session) IsQuery(sqlText string) (bool, error) {
	st, err := s.check(sqlText)
	return st.Type == duckdb.STATEMENT_TYPE_SELECT, err
}

// ParamNames checks a statement for the session and returns the names of the parameters ($name or
// ?) it needs bound. Nothing runs.
func (s *Session) ParamNames(sqlText string) ([]string, error) {
	st, err := s.check(sqlText)
	return st.Params, err
}

// CopyQuery writes a query's result to a file in the workspace's files directory with COPY, which
// people's SQL may not run itself: the query is checked as the session's (it must be a SELECT), then
// the COPY around it is built here. options is COPY's option list, e.g. "FORMAT csv, HEADER true".
// Returns the rows written.
func (s *Session) CopyQuery(ctx context.Context, query string, params Params, file, options string) (int64, error) {
	isQuery, err := s.IsQuery(query)
	if err != nil {
		return 0, err
	}
	if !isQuery {
		return 0, apperr.Invalid("Only a query (SELECT) can be exported")
	}
	if !inside(s.Files, file) {
		return 0, fmt.Errorf("export file %s is outside the workspace's files", file)
	}
	copySQL := "COPY " + Subquery(query) + " TO " + String(file) + " (" + options + ")"
	// The COPY is checked too: still a single statement, so query text can't escape the wrapper.
	trusted := &Session{conn: s.conn, access: Trusted, Files: s.Files}
	return trusted.Exec(ctx, copySQL, params)
}

// Explain is the plan of a query as JSON (EXPLAIN (FORMAT json)), without running it. The query is
// checked as the session's (it must be a SELECT); the EXPLAIN around it is built here, never ANALYZE.
func (s *Session) Explain(ctx context.Context, query string, params Params) (string, error) {
	isQuery, err := s.IsQuery(query)
	if err != nil {
		return "", err
	}
	if !isQuery {
		return "", apperr.Invalid("Only a query (SELECT) has a plan to estimate")
	}
	trusted := &Session{conn: s.conn, access: Trusted, Files: s.Files}
	var key, plan string
	err = trusted.QueryRow(ctx, "EXPLAIN (FORMAT json) "+WithoutTerminator(query), []any{params}, &key, &plan)
	return plan, err
}

// inside reports whether path is in dir.
func inside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Validate checks sqlText as a session with access a checks a statement before running it: one
// statement, of a type a allows, that parses and binds (its tables, columns and functions exist). The
// check happens in a read-only session, and nothing runs.
func (e *Engine) Validate(ctx context.Context, workspaceID int64, a Access, sqlText string) error {
	return e.Session(ctx, workspaceID, ReadOnly, func(_ context.Context, s *Session) error {
		_, err := (&Session{conn: s.conn, access: a, Files: s.Files}).check(sqlText)
		return err
	})
}
