// Package reference edits small hand-maintained tables cell by cell: mappings, overrides, targets, alias
// lists. Any plain table of at most MaxRows rows can be made editable, or created empty. Its rows get a
// stable key (entities.RowKeyColumn), each change is checked against the value the editor saw, and the
// changes are kept as a history that can be reverted one by one. A reference table can't be refreshed
// or replaced from its source while it is editable: that would drop its edits.
package reference

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/tabular"
	"github.com/IEP/workbench/internal/tx"
	"github.com/IEP/workbench/internal/workspace"
)

// Limits that keep a reference table a grid someone edits by hand.
const (
	MaxRows = 10_000
	// MaxOps bounds one Apply (a pasted block is one Apply).
	MaxOps = 20_000
	// DefaultHistory and MaxHistory bound History.
	DefaultHistory = 100
	MaxHistory     = 1000
)

// Service edits reference tables.
type Service struct {
	engine  *duck.Engine
	catalog *analysis.Catalog
	refs    domain.ReferenceRepo
	users   domain.UserRepo
	tx      tx.Runner

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewService is the reference table service.
func NewService(engine *duck.Engine, catalog *analysis.Catalog, refs domain.ReferenceRepo, users domain.UserRepo, tx tx.Runner) *Service {
	return &Service{engine: engine, catalog: catalog, refs: refs, users: users, tx: tx, locks: map[string]*sync.Mutex{}}
}

// lock serializes the edits of one table, so each sees the one before it.
func (s *Service) lock(workspaceID int64, table string) func() {
	key := fmt.Sprintf("%d:%s", workspaceID, strings.ToLower(table))
	s.mu.Lock()
	m, ok := s.locks[key]
	if !ok {
		m = &sync.Mutex{}
		s.locks[key] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// Column is an editable column and its DuckDB type.
type Column struct {
	Name string
	Type string
}

// Row is a row of a reference table: its key (0 when it has none yet: only editors' reads assign them)
// and its values in column order, as text (null is NULL).
type Row struct {
	Key    int64
	Values []null.String
}

// Grid is a reference table's rows, by key.
type Grid struct {
	Table   string
	Columns []Column
	Rows    []Row
}

// Username is the name of a user, or "" if gone.
func (s *Service) Username(ctx context.Context, userID int64) string {
	u, err := s.users.Get(ctx, userID)
	if err != nil {
		return ""
	}
	return u.Username
}

func requireEditor(access entities.WorkspaceAccess) error {
	if workspace.SQLAccess(access) == duck.ReadOnly {
		return apperr.Forbidden("Only editors can edit tables")
	}
	return nil
}

// simpleType matches the column types a grid edits: scalars (VARCHAR, DECIMAL(18,2), TIMESTAMP WITH TIME
// ZONE…), not lists, structs, maps or unions. Types come from DuckDB itself; this also keeps them safe to
// put in a CAST.
var simpleType = regexp.MustCompile(`^[A-Z][A-Z0-9_ ]*(\(\d+(,\s*\d+)?\))?$`)

// table describes name and checks it can be a reference table: a plain table (not an analysis, a view
// or a macro) whose columns are scalars.
func (s *Service) table(ctx context.Context, access entities.WorkspaceAccess, name string) (analysis.Table, []Column, error) {
	t, err := s.catalog.Describe(ctx, access, strings.TrimSpace(name))
	if err != nil {
		return t, nil, err
	}
	if t.IsAnalysis || t.Engine != analysis.EngineTable {
		return t, nil, apperr.Invalid("Only plain tables can be edited; '%s' is %s", t.Name, describeKind(t))
	}
	var cols []Column
	for _, c := range t.Columns {
		if strings.EqualFold(c.Name, entities.RowKeyColumn) {
			continue
		}
		if !simpleType.MatchString(c.Type) {
			return t, nil, apperr.Invalid("Column %s is a %s: only tables of plain values (text, numbers, dates, booleans) can be edited", c.Name, c.Type)
		}
		cols = append(cols, Column{Name: c.Name, Type: c.Type})
	}
	return t, cols, nil
}

func describeKind(t analysis.Table) string {
	switch {
	case t.IsAnalysis:
		return "an analysis"
	case t.Engine == analysis.EngineView:
		return "a view"
	case t.Engine == analysis.EngineMacro:
		return "a table macro"
	}
	return "not a table"
}

// reference is the reference table record of a table, or an error saying it isn't editable.
func (s *Service) reference(ctx context.Context, workspaceID int64, table string) (entities.ReferenceTable, error) {
	r, err := s.refs.ByTable(ctx, workspaceID, table)
	if errors.Is(err, entities.ErrNotFound) {
		return r, apperr.Invalid("'%s' isn't editable; make it editable first (workbench tables editable %s)", table, table)
	}
	return r, err
}

// hasKey reports whether the table has its key column.
func hasKey(t analysis.Table) bool {
	return slices.ContainsFunc(t.Columns, func(c analysis.Column) bool { return strings.EqualFold(c.Name, entities.RowKeyColumn) })
}

// ensureKeys adds the key column if the table lacks it and gives a key to each row without one or with
// a key another row has (rows added or copied with raw SQL). It writes only when something is missing.
func ensureKeys(ctx context.Context, ses *duck.Session, table string, has bool) error {
	t, key := duck.Ident(table), duck.Ident(entities.RowKeyColumn)
	if !has {
		if _, err := ses.Exec(ctx, "ALTER TABLE "+t+" ADD COLUMN "+key+" BIGINT"); err != nil {
			return err
		}
	}
	missing := "SELECT rowid AS r FROM " + t + " QUALIFY " + key + " IS NULL OR row_number() OVER (PARTITION BY " + key + " ORDER BY rowid) > 1"
	var n int64
	if err := ses.QueryRow(ctx, "SELECT count(*) FROM ("+missing+")", nil, &n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	_, err := ses.Exec(ctx, "UPDATE "+t+" SET "+key+" = k.n FROM (SELECT r, (SELECT coalesce(max("+key+"), 0) FROM "+t+") + row_number() OVER (ORDER BY r) AS n FROM ("+missing+")) k WHERE "+t+".rowid = k.r")
	return err
}

// count is the table's row count.
func count(ctx context.Context, ses *duck.Session, table string) (int64, error) {
	var n int64
	err := ses.QueryRow(ctx, "SELECT count(*) FROM "+duck.Ident(table), nil, &n)
	return n, err
}

// Mark makes a plain table editable: its rows get keys, and from now on it can't be refreshed or
// replaced from its source. Refused for tables over MaxRows rows and for imports on a refresh schedule.
func (s *Service) Mark(ctx context.Context, access entities.WorkspaceAccess, name string) (analysis.Table, error) {
	if err := requireEditor(access); err != nil {
		return analysis.Table{}, err
	}
	t, _, err := s.table(ctx, access, name)
	if err != nil {
		return t, err
	}
	if workspace.IsRegistryTable(t.Name) {
		return t, apperr.Conflict("'%s' is the entity registry's copy: edit the registry instead (workbench entities)", t.Name)
	}
	if t.Editable {
		return t, nil
	}
	if t.IsSource && t.Source.Schedule.EveryMinutes.Valid {
		return t, apperr.Conflict("'%s' refreshes on a schedule, which would drop its edits; clear the schedule first", t.Name)
	}
	defer s.lock(access.WorkspaceID(), t.Name)()
	err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		n, err := count(ctx, ses, t.Name)
		if err != nil {
			return err
		}
		if n > MaxRows {
			return apperr.Invalid("'%s' has %d rows; only tables of up to %d rows can be edited", t.Name, n, MaxRows)
		}
		return ensureKeys(ctx, ses, t.Name, hasKey(t))
	})
	if err != nil {
		return t, err
	}
	if _, err := s.refs.Create(ctx, entities.ReferenceTable{
		WorkspaceID: access.WorkspaceID(), Table: t.Name, CreatedBy: null.IntFrom(access.UserID), CreatedAt: entities.Now(),
	}); err != nil {
		return t, err
	}
	return s.catalog.Describe(ctx, access, t.Name)
}

// Unmark makes a reference table a plain table again: its key column and its history go, and it can be
// refreshed or replaced again.
func (s *Service) Unmark(ctx context.Context, access entities.WorkspaceAccess, name string) (analysis.Table, error) {
	if err := requireEditor(access); err != nil {
		return analysis.Table{}, err
	}
	t, err := s.catalog.Describe(ctx, access, strings.TrimSpace(name))
	if err != nil {
		return t, err
	}
	if !t.Editable {
		return t, nil
	}
	defer s.lock(access.WorkspaceID(), t.Name)()
	if hasKey(t) {
		err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
			_, err := ses.Exec(ctx, "ALTER TABLE "+duck.Ident(t.Name)+" DROP COLUMN IF EXISTS "+duck.Ident(entities.RowKeyColumn))
			return err
		})
		if err != nil {
			return t, err
		}
	}
	if err := s.refs.Delete(ctx, access.WorkspaceID(), t.Name); err != nil {
		return t, err
	}
	return s.catalog.Describe(ctx, access, t.Name)
}

// Create makes a new, empty reference table with the given columns. Types are those an import offers
// (tabular.TypeChoices); "" is VARCHAR.
func (s *Service) Create(ctx context.Context, access entities.WorkspaceAccess, name string, columns []Column) (analysis.Table, error) {
	if err := requireEditor(access); err != nil {
		return analysis.Table{}, err
	}
	name, err := s.catalog.RequireNewName(ctx, access, name)
	if err != nil {
		return analysis.Table{}, err
	}
	if len(columns) == 0 {
		return analysis.Table{}, apperr.Invalid("Give the table at least one column")
	}
	defs := make([]string, 0, len(columns)+1)
	seen := map[string]bool{}
	for _, c := range columns {
		cname := strings.TrimSpace(c.Name)
		ctype, err := columnType(cname, c.Type)
		if err != nil {
			return analysis.Table{}, err
		}
		if seen[strings.ToLower(cname)] {
			return analysis.Table{}, apperr.Invalid("Column %s is given twice", cname)
		}
		seen[strings.ToLower(cname)] = true
		defs = append(defs, duck.Ident(cname)+" "+ctype)
	}
	defs = append(defs, duck.Ident(entities.RowKeyColumn)+" BIGINT")
	defer s.lock(access.WorkspaceID(), name)()
	err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		_, err := ses.Exec(ctx, "CREATE TABLE "+duck.Ident(name)+" ("+strings.Join(defs, ", ")+")")
		return err
	})
	if err != nil {
		return analysis.Table{}, err
	}
	if _, err := s.refs.Create(ctx, entities.ReferenceTable{
		WorkspaceID: access.WorkspaceID(), Table: name, CreatedBy: null.IntFrom(access.UserID), CreatedAt: entities.Now(),
	}); err != nil {
		return analysis.Table{}, err
	}
	return s.catalog.Describe(ctx, access, name)
}

// columnType checks a new column's name and type; "" is VARCHAR.
func columnType(name, typ string) (string, error) {
	if !duck.IsValidIdentifier(name) {
		return "", apperr.Invalid("Invalid column name '%s': use letters, digits and _, starting with a letter or _ (max 63).", name)
	}
	if strings.EqualFold(name, entities.RowKeyColumn) {
		return "", apperr.Invalid("%s is reserved for the row key", entities.RowKeyColumn)
	}
	t := strings.ToUpper(strings.TrimSpace(typ))
	if t == "" {
		return "VARCHAR", nil
	}
	if !slices.Contains(tabular.TypeChoices(), t) {
		return "", apperr.Invalid("Column %s: type %s isn't offered; use one of %s", name, typ, strings.Join(tabular.TypeChoices(), ", "))
	}
	return t, nil
}

// Rows reads a reference table's rows, by key. An editor's read first gives keys to rows added with raw
// SQL, so every row can be edited.
func (s *Service) Rows(ctx context.Context, access entities.WorkspaceAccess, name string) (Grid, error) {
	t, cols, err := s.table(ctx, access, name)
	if err != nil {
		return Grid{}, err
	}
	if !t.Editable {
		return Grid{}, apperr.Invalid("'%s' isn't editable; make it editable first (workbench tables editable %s)", t.Name, t.Name)
	}
	g := Grid{Table: t.Name, Columns: cols, Rows: []Row{}}
	keyed := hasKey(t)
	if requireEditor(access) == nil {
		release := s.lock(access.WorkspaceID(), t.Name)
		err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
			return ensureKeys(ctx, ses, t.Name, keyed)
		})
		release()
		if err != nil {
			return g, err
		}
		keyed = true
	}
	key := "NULL"
	if keyed {
		key = duck.Ident(entities.RowKeyColumn)
	}
	sel := []string{"coalesce(" + key + ", 0)"}
	for _, c := range cols {
		sel = append(sel, "CAST("+duck.Ident(c.Name)+" AS VARCHAR)")
	}
	q := "SELECT " + strings.Join(sel, ", ") + " FROM " + duck.Ident(t.Name) + " ORDER BY " + key + " NULLS LAST, rowid LIMIT " + fmt.Sprint(MaxRows)
	err = s.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		rows, err := ses.Query(ctx, q)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			r := Row{Values: make([]null.String, len(cols))}
			dest := []any{&r.Key}
			for i := range r.Values {
				dest = append(dest, &r.Values[i])
			}
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			g.Rows = append(g.Rows, r)
		}
		return rows.Err()
	})
	return g, err
}

// OpKind is what an Op does.
type OpKind int

// The operations of Apply.
const (
	OpSet OpKind = iota + 1
	OpInsert
	OpDelete
)

// Op is one change of Apply.
type Op struct {
	Kind OpKind
	// Set and delete: the row.
	Key int64
	// Set: the column, the value the editor saw (null: NULL) and the new value (null: NULL; "" is NULL
	// for any column but text).
	Column string
	Old    null.String
	New    null.String
	// Insert: column → value; columns left out are NULL.
	Values map[string]null.String
	// Insert, for reverting a delete only: put the row back under its old key if it's free.
	reuseKey int64
}

// OpError says why an op of Apply can't be made: a value that doesn't fit its column's type, or a
// conflict (the cell or row changed since the editor read it).
type OpError struct {
	// Index of the op.
	Op       int
	Column   string
	Message  string
	Conflict bool
}

// Result is the outcome of Apply: either every op was made (Errors empty) or none was.
type Result struct {
	Errors []OpError
	// The keys of the inserted rows, in op order.
	Inserted []int64
	// The edits recorded, in op order.
	Edits []entities.ReferenceEdit
}

// Apply makes ops on a reference table, all or none. Each set is checked against the value the editor
// saw, so two editors never silently overwrite each other; a value that doesn't fit its column comes
// back as an error on that cell. Every change made is recorded in the table's history.
func (s *Service) Apply(ctx context.Context, access entities.WorkspaceAccess, name string, ops []Op) (Result, error) {
	return s.apply(ctx, access, name, ops, null.Int{})
}

func (s *Service) apply(ctx context.Context, access entities.WorkspaceAccess, name string, ops []Op, reverts null.Int) (Result, error) {
	if err := requireEditor(access); err != nil {
		return Result{}, err
	}
	if len(ops) == 0 {
		return Result{}, apperr.Invalid("Nothing to change")
	}
	if len(ops) > MaxOps {
		return Result{}, apperr.Invalid("At most %d changes at once", MaxOps)
	}
	t, cols, err := s.table(ctx, access, name)
	if err != nil {
		return Result{}, err
	}
	ref, err := s.reference(ctx, access.WorkspaceID(), t.Name)
	if err != nil {
		return Result{}, err
	}
	defer s.lock(access.WorkspaceID(), t.Name)()
	var res Result
	err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		if err := ensureKeys(ctx, ses, t.Name, hasKey(t)); err != nil {
			return err
		}
		if _, err := ses.Exec(ctx, "BEGIN TRANSACTION"); err != nil {
			return err
		}
		committed := false
		defer func() {
			if !committed {
				// The connection goes back to the pool: never with a transaction open.
				_, _ = ses.Exec(context.WithoutCancel(ctx), "ROLLBACK")
			}
		}()
		e := editor{ses: ses, table: t.Name, cols: cols, by: null.IntFrom(access.UserID), at: entities.Now(), ref: ref.ID, reverts: reverts}
		for i, op := range ops {
			if err := e.do(ctx, i, op, &res); err != nil {
				return err
			}
		}
		if len(res.Errors) > 0 {
			res.Inserted, res.Edits = nil, nil
			return nil
		}
		n, err := count(ctx, ses, t.Name)
		if err != nil {
			return err
		}
		if n > MaxRows {
			return apperr.Invalid("A reference table holds at most %d rows; this would make %d", MaxRows, n)
		}
		// The history is written with the rows: if the commit fails, so does the history.
		return s.tx.Execute(ctx, func(ctx context.Context) error {
			for i := range res.Edits {
				id, err := s.refs.AddEdit(ctx, res.Edits[i])
				if err != nil {
					return err
				}
				res.Edits[i].ID = id
			}
			if _, err := ses.Exec(ctx, "COMMIT"); err != nil {
				return err
			}
			committed = true
			return nil
		})
	})
	return res, err
}

// editor makes the ops of one Apply inside its DuckDB transaction.
type editor struct {
	ses     *duck.Session
	table   string
	cols    []Column
	by      null.Int
	at      time.Time
	ref     int64
	reverts null.Int
}

func (e *editor) column(name string) (Column, bool) {
	i := slices.IndexFunc(e.cols, func(c Column) bool { return strings.EqualFold(c.Name, name) })
	if i < 0 {
		return Column{}, false
	}
	return e.cols[i], true
}

func (e *editor) edit(kind entities.ReferenceEditKind) entities.ReferenceEdit {
	return entities.ReferenceEdit{ReferenceID: e.ref, Kind: kind, Reverts: e.reverts, EditedBy: e.by, EditedAt: e.at}
}

// value normalizes a new value: "" is NULL except in text columns.
func value(c Column, v null.String) null.String {
	if v.Valid && v.String == "" && !isText(c.Type) {
		return null.String{}
	}
	return v
}

func isText(typ string) bool {
	return typ == "VARCHAR" || strings.HasPrefix(typ, "VARCHAR(")
}

// fits checks v converts to c's type, returning the message for the cell when it doesn't.
func (e *editor) fits(ctx context.Context, c Column, v null.String) (string, error) {
	if !v.Valid || isText(c.Type) {
		return "", nil
	}
	var ok bool
	if err := e.ses.QueryRow(ctx, "SELECT TRY_CAST(? AS "+c.Type+") IS NOT NULL", []any{v.String}, &ok); err != nil {
		return "", err
	}
	if !ok {
		return fmt.Sprintf("'%s' isn't a valid %s", v.String, c.Type), nil
	}
	return "", nil
}

// current is a row's value in column c as text, and whether the row exists.
func (e *editor) current(ctx context.Context, key int64, c Column) (null.String, bool, error) {
	var v null.String
	err := e.ses.QueryRow(ctx, "SELECT CAST("+duck.Ident(c.Name)+" AS VARCHAR) FROM "+duck.Ident(e.table)+" WHERE "+duck.Ident(entities.RowKeyColumn)+" = ?", []any{key}, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return v, false, nil
	}
	return v, err == nil, err
}

// row is a row's values as text, by column, and whether it exists.
func (e *editor) row(ctx context.Context, key int64) (map[string]null.String, bool, error) {
	sel := make([]string, len(e.cols))
	vals := make([]null.String, len(e.cols))
	dest := make([]any, len(e.cols))
	for i, c := range e.cols {
		sel[i] = "CAST(" + duck.Ident(c.Name) + " AS VARCHAR)"
		dest[i] = &vals[i]
	}
	err := e.ses.QueryRow(ctx, "SELECT "+strings.Join(sel, ", ")+" FROM "+duck.Ident(e.table)+" WHERE "+duck.Ident(entities.RowKeyColumn)+" = ?", []any{key}, dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	out := make(map[string]null.String, len(e.cols))
	for i, c := range e.cols {
		out[c.Name] = vals[i]
	}
	return out, true, nil
}

// do makes one op, adding its edit to res, or an OpError when it can't be made. err is a failure.
func (e *editor) do(ctx context.Context, i int, op Op, res *Result) error {
	fail := func(column, msg string, conflict bool) {
		res.Errors = append(res.Errors, OpError{Op: i, Column: column, Message: msg, Conflict: conflict})
	}
	key := duck.Ident(entities.RowKeyColumn)
	switch op.Kind {
	case OpSet:
		c, ok := e.column(op.Column)
		if !ok {
			fail(op.Column, fmt.Sprintf("No column %s", op.Column), false)
			return nil
		}
		cur, exists, err := e.current(ctx, op.Key, c)
		if err != nil {
			return err
		}
		if !exists {
			fail(c.Name, fmt.Sprintf("Row %d no longer exists", op.Key), true)
			return nil
		}
		if cur != op.Old {
			fail(c.Name, fmt.Sprintf("Changed meanwhile to %s; reload and try again", show(cur)), true)
			return nil
		}
		v := value(c, op.New)
		if msg, err := e.fits(ctx, c, v); err != nil || msg != "" {
			if msg != "" {
				fail(c.Name, msg, false)
			}
			return err
		}
		if _, err := e.ses.Exec(ctx, "UPDATE "+duck.Ident(e.table)+" SET "+duck.Ident(c.Name)+" = CAST(? AS "+c.Type+") WHERE "+key+" = ?", v, op.Key); err != nil {
			return err
		}
		now, _, err := e.current(ctx, op.Key, c)
		if err != nil {
			return err
		}
		if now == cur {
			return nil // no change: nothing to record
		}
		ed := e.edit(entities.EditSet)
		ed.RowKey, ed.Column, ed.Old, ed.New = null.IntFrom(op.Key), null.StringFrom(c.Name), cur, now
		res.Edits = append(res.Edits, ed)
	case OpInsert:
		names := []string{key}
		marks := []string{"?"}
		var args []any
		var next int64
		if err := e.ses.QueryRow(ctx, "SELECT coalesce(max("+key+"), 0) + 1 FROM "+duck.Ident(e.table), nil, &next); err != nil {
			return err
		}
		if op.reuseKey > 0 {
			if _, taken, err := e.row(ctx, op.reuseKey); err != nil {
				return err
			} else if !taken {
				next = op.reuseKey
			}
		}
		args = append(args, next)
		bad := false
		for name, raw := range op.Values {
			c, ok := e.column(name)
			if !ok {
				fail(name, fmt.Sprintf("No column %s", name), false)
				bad = true
				continue
			}
			v := value(c, raw)
			msg, err := e.fits(ctx, c, v)
			if err != nil {
				return err
			}
			if msg != "" {
				fail(c.Name, msg, false)
				bad = true
				continue
			}
			names = append(names, duck.Ident(c.Name))
			marks = append(marks, "CAST(? AS "+c.Type+")")
			args = append(args, v)
		}
		if bad {
			return nil
		}
		if _, err := e.ses.Exec(ctx, "INSERT INTO "+duck.Ident(e.table)+" ("+strings.Join(names, ", ")+") VALUES ("+strings.Join(marks, ", ")+")", args...); err != nil {
			return err
		}
		row, _, err := e.row(ctx, next)
		if err != nil {
			return err
		}
		ed := e.edit(entities.EditInsert)
		ed.RowKey, ed.Row = null.IntFrom(next), row
		res.Edits = append(res.Edits, ed)
		res.Inserted = append(res.Inserted, next)
	case OpDelete:
		row, exists, err := e.row(ctx, op.Key)
		if err != nil {
			return err
		}
		if !exists {
			fail("", fmt.Sprintf("Row %d no longer exists", op.Key), true)
			return nil
		}
		if _, err := e.ses.Exec(ctx, "DELETE FROM "+duck.Ident(e.table)+" WHERE "+key+" = ?", op.Key); err != nil {
			return err
		}
		ed := e.edit(entities.EditDelete)
		ed.RowKey, ed.Row = null.IntFrom(op.Key), row
		res.Edits = append(res.Edits, ed)
	default:
		fail("", "Unknown change", false)
	}
	return nil
}

func show(v null.String) string {
	if !v.Valid {
		return "empty (NULL)"
	}
	return "'" + v.String + "'"
}

// AddColumn adds a column (NULL in every row) to a reference table. Types are those an import offers;
// "" is VARCHAR.
func (s *Service) AddColumn(ctx context.Context, access entities.WorkspaceAccess, name, column, typ string) (analysis.Table, error) {
	if err := requireEditor(access); err != nil {
		return analysis.Table{}, err
	}
	t, cols, err := s.table(ctx, access, name)
	if err != nil {
		return t, err
	}
	ref, err := s.reference(ctx, access.WorkspaceID(), t.Name)
	if err != nil {
		return t, err
	}
	column = strings.TrimSpace(column)
	ctype, err := columnType(column, typ)
	if err != nil {
		return t, err
	}
	if slices.ContainsFunc(cols, func(c Column) bool { return strings.EqualFold(c.Name, column) }) {
		return t, apperr.Conflict("'%s' already has a column %s", t.Name, column)
	}
	defer s.lock(access.WorkspaceID(), t.Name)()
	err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		_, err := ses.Exec(ctx, "ALTER TABLE "+duck.Ident(t.Name)+" ADD COLUMN "+duck.Ident(column)+" "+ctype)
		return err
	})
	if err != nil {
		return t, err
	}
	ed := entities.ReferenceEdit{
		ReferenceID: ref.ID, Kind: entities.EditAddColumn, Column: null.StringFrom(column), New: null.StringFrom(ctype),
		EditedBy: null.IntFrom(access.UserID), EditedAt: entities.Now(),
	}
	if _, err := s.refs.AddEdit(ctx, ed); err != nil {
		return t, err
	}
	return s.catalog.Describe(ctx, access, t.Name)
}

// History is a reference table's latest edits first, at most limit (0: DefaultHistory).
func (s *Service) History(ctx context.Context, access entities.WorkspaceAccess, name string, limit int) ([]entities.ReferenceEdit, error) {
	t, err := s.catalog.Describe(ctx, access, strings.TrimSpace(name))
	if err != nil {
		return nil, err
	}
	ref, err := s.reference(ctx, access.WorkspaceID(), t.Name)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultHistory
	}
	return s.refs.Edits(ctx, ref.ID, min(limit, MaxHistory))
}

// Revert undoes one edit with the opposite edit, checked like any other: a cell set back only if it
// still holds the edit's value, an added row deleted if it still exists, a deleted row added back
// (under its old key when free). Adding a column isn't reverted (drop it with SQL).
func (s *Service) Revert(ctx context.Context, access entities.WorkspaceAccess, name string, editID int64) (Result, error) {
	if err := requireEditor(access); err != nil {
		return Result{}, err
	}
	t, err := s.catalog.Describe(ctx, access, strings.TrimSpace(name))
	if err != nil {
		return Result{}, err
	}
	ref, err := s.reference(ctx, access.WorkspaceID(), t.Name)
	if err != nil {
		return Result{}, err
	}
	ed, err := s.refs.Edit(ctx, ref.ID, editID)
	if errors.Is(err, entities.ErrNotFound) {
		return Result{}, apperr.NotFound("No edit %d of '%s'", editID, t.Name)
	}
	if err != nil {
		return Result{}, err
	}
	var op Op
	switch ed.Kind {
	case entities.EditSet:
		op = Op{Kind: OpSet, Key: ed.RowKey.Int64, Column: ed.Column.String, Old: ed.New, New: ed.Old}
	case entities.EditInsert:
		op = Op{Kind: OpDelete, Key: ed.RowKey.Int64}
	case entities.EditDelete:
		// Columns dropped since are left out.
		values := map[string]null.String{}
		for col, v := range ed.Row {
			if slices.ContainsFunc(t.Columns, func(c analysis.Column) bool { return strings.EqualFold(c.Name, col) }) {
				values[col] = v
			}
		}
		op = Op{Kind: OpInsert, Values: values, reuseKey: ed.RowKey.Int64}
	default:
		return Result{}, apperr.Invalid("Adding a column can't be reverted here; drop the column with SQL")
	}
	return s.apply(ctx, access, t.Name, []Op{op}, null.IntFrom(ed.ID))
}
