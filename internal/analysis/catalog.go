package analysis

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/workspace"
)

// Kind is what a workspace table is.
type Kind string

// The kinds of workspace table, as KindOf decides.
const (
	// KindSource is an imported table.
	KindSource Kind = "source"
	// KindAnalysis is a named analysis (a view, a table, or a table macro when it has parameters).
	KindAnalysis Kind = "analysis"
	// KindTable is any other table.
	KindTable Kind = "table"
	// KindView is any other view (or table macro).
	KindView Kind = "view"
)

// The catalog's engines: what kind of DuckDB object a name is.
const (
	EngineTable = "Table"
	EngineView  = "View"
	// EngineMacro is a table macro: a parameterized analysis, read as name(value, …).
	EngineMacro = "Macro"
)

// Column is a table column and its DuckDB type.
type Column struct {
	Name string
	Type string
	// The column's note; "" when it has none.
	Description string
}

// Table is a workspace table with what the workbench knows about it.
type Table struct {
	Name   string
	Kind   Kind
	Engine string
	// The table's note; "" when it has none.
	Description string
	// Estimated, for tables; unknown for views and macros.
	Rows null.Int
	// Unknown: DuckDB doesn't report a table's size.
	Bytes   null.Int
	Columns []Column
	// Set when it's an import.
	Source   entities.DataSource
	IsSource bool
	// Set when it's an analysis.
	Analysis   entities.Analysis
	IsAnalysis bool
	// Set when it's a cube's pre-aggregation: that cube's name.
	Cube string
	// Edited cell by cell (a reference table).
	Editable bool
	// A system table: the entity registry's copy, rebuilt by the server. Queryable, but not the user's
	// to change, and left out of table lists.
	System    bool
	DependsOn []string
	UsedBy    []string
}

// object is a table, view or table macro of a workspace database.
type object struct {
	Name   string
	Engine string
	Rows   null.Int
	// How many parameters a table macro takes.
	Params int
	// The entity registry's copy, written by the server (workspace.IsRegistryCopy).
	System bool
}

// Catalog is everything in a workspace database, whatever made it: imported sources, analyses, and
// tables, views or macros created with raw SQL. One place decides whether a name is free, what depends
// on what, and how deletes cascade.
type Catalog struct {
	engine   *duck.Engine
	sources  domain.DataSourceRepo
	analyses domain.AnalysisRepo
	cubes    domain.CubeRepo
	notes    domain.TableNoteRepo
	refs     domain.ReferenceRepo
	// More kept by table name (Track).
	tracked []TableMetadata
}

// TableMetadata is something else kept by table name: it goes when the table is dropped (or its name
// found free) and follows the table when an analysis is renamed.
type TableMetadata interface {
	DeleteTable(ctx context.Context, workspaceID int64, table string) error
	RenameTable(ctx context.Context, workspaceID int64, from, to string) error
}

// Track has m forgotten and renamed with the tables. Call it while the app is assembled, before any
// request.
func (c *Catalog) Track(m TableMetadata) { c.tracked = append(c.tracked, m) }

func (c *Catalog) deleteTracked(ctx context.Context, workspaceID int64, table string) error {
	for _, m := range c.tracked {
		if err := m.DeleteTable(ctx, workspaceID, table); err != nil {
			return err
		}
	}
	return nil
}

func (c *Catalog) renameTracked(ctx context.Context, workspaceID int64, from, to string) error {
	for _, m := range c.tracked {
		if err := m.DeleteTable(ctx, workspaceID, to); err != nil {
			return err
		}
		if err := m.RenameTable(ctx, workspaceID, from, to); err != nil {
			return err
		}
	}
	return nil
}

// NewCatalog reads and drops the objects of workspace databases. Cubes count as users of the tables
// they read. Notes on tables and columns, and a reference table's edit history, go with the tables they
// describe.
func NewCatalog(engine *duck.Engine, sources domain.DataSourceRepo, analyses domain.AnalysisRepo, cubes domain.CubeRepo,
	notes domain.TableNoteRepo, refs domain.ReferenceRepo,
) *Catalog {
	return &Catalog{engine: engine, sources: sources, analyses: analyses, cubes: cubes, notes: notes, refs: refs}
}

// RequireNewName validates a new table or analysis name and checks nothing in the workspace uses it:
// imports, analyses and every DuckDB table, view or table macro (names are case-insensitive, and a
// macro may share a name with a table, so all three are checked).
func (c *Catalog) RequireNewName(ctx context.Context, access entities.WorkspaceAccess, raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", apperr.Invalid("name is required")
	}
	if !duck.IsValidIdentifier(name) {
		return "", apperr.Invalid("Use letters, digits and _ for the name, starting with a letter or _ (max 63)")
	}
	if strings.HasSuffix(strings.ToLower(name), workspace.TempSuffix) {
		return "", apperr.Invalid("Names ending in %s are reserved", workspace.TempSuffix)
	}
	if workspace.IsRegistryTable(name) {
		return "", apperr.Invalid("'%s' is reserved for the entity registry's copy", name)
	}
	taken := apperr.Conflict("Something named '%s' already exists in this workspace", name)
	if _, err := c.sources.ByTable(ctx, access.WorkspaceID(), name); err == nil {
		return "", taken
	} else if !errors.Is(err, entities.ErrNotFound) {
		return "", err
	}
	if _, err := c.analyses.ByName(ctx, access.WorkspaceID(), name); err == nil {
		return "", taken
	} else if !errors.Is(err, entities.ErrNotFound) {
		return "", err
	}
	engine, err := c.Engine(ctx, access, name)
	if err != nil {
		return "", err
	}
	if engine != "" {
		return "", taken
	}
	// Nothing has the name, so notes and edit history left on it (by a table dropped with raw SQL, which
	// skips forget) are stale: they must not attach to what takes the name now.
	if err := c.notes.DeleteTable(ctx, access.WorkspaceID(), name); err != nil {
		return "", err
	}
	if err := c.refs.Delete(ctx, access.WorkspaceID(), name); err != nil {
		return "", err
	}
	if err := c.deleteTracked(ctx, access.WorkspaceID(), name); err != nil {
		return "", err
	}
	return name, nil
}

// Engine is what a workspace object is (EngineTable, EngineView or EngineMacro), or "" if there's
// none. Names compare case-insensitively, as DuckDB resolves them.
func (c *Catalog) Engine(ctx context.Context, access entities.WorkspaceAccess, name string) (string, error) {
	objs, err := c.objects(ctx, access)
	if err != nil {
		return "", err
	}
	if o, ok := find(objs, name); ok {
		return o.Engine, nil
	}
	return "", nil
}

// find is the object called name (case-insensitively); tables and views before macros.
func find(objs []object, name string) (object, bool) {
	i := slices.IndexFunc(objs, func(o object) bool { return strings.EqualFold(o.Name, name) && o.Engine != EngineMacro })
	if i < 0 {
		i = slices.IndexFunc(objs, func(o object) bool { return strings.EqualFold(o.Name, name) })
	}
	if i < 0 {
		return object{}, false
	}
	return objs[i], true
}

// Dependents are the analyses, and the cubes ("cube orders"), that read name directly.
func (c *Catalog) Dependents(ctx context.Context, access entities.WorkspaceAccess, name string) ([]string, error) {
	all, err := c.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	cubes, err := c.CubesUsing(ctx, access, name)
	if err != nil {
		return nil, err
	}
	out := UsedBy(all, name)
	for _, cb := range cubes {
		out = append(out, "cube "+cb)
	}
	return out, nil
}

// CubesUsing names the cubes whose SQL reads name.
func (c *Catalog) CubesUsing(ctx context.Context, access entities.WorkspaceAccess, name string) ([]string, error) {
	cubes, err := c.cubes.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, cb := range cubes {
		if slices.ContainsFunc(cb.DependsOn, func(d string) bool { return strings.EqualFold(d, name) }) {
			out = append(out, cb.Name)
		}
	}
	return out, nil
}

// UsedBy names the analyses of all that read name directly.
func UsedBy(all []entities.Analysis, name string) []string {
	out := []string{}
	for _, a := range all {
		if slices.ContainsFunc(a.DependsOn, func(d string) bool { return strings.EqualFold(d, name) }) {
			out = append(out, a.Name)
		}
	}
	return out
}

// Describe is one table: columns, size, origin, dependencies.
func (c *Catalog) Describe(ctx context.Context, access entities.WorkspaceAccess, name string) (Table, error) {
	var t Table
	var obj object
	err := c.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		objs, err := listObjects(ctx, ses)
		if err != nil {
			return err
		}
		var ok bool
		if obj, ok = find(objs, name); !ok {
			return apperr.NotFound("No table named '%s'", name)
		}
		if obj.Engine != EngineMacro {
			t.Columns, err = columns(ctx, ses, obj.Name)
		}
		return err
	})
	if err != nil {
		return Table{}, err
	}
	t.Name, t.Engine, t.Rows, t.System, t.DependsOn = obj.Name, obj.Engine, obj.Rows, obj.System, []string{}
	if t.Source, err = c.sources.ByTable(ctx, access.WorkspaceID(), obj.Name); err == nil {
		t.IsSource = true
	} else if !errors.Is(err, entities.ErrNotFound) {
		return Table{}, err
	}
	all, err := c.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return Table{}, err
	}
	if j := slices.IndexFunc(all, func(a entities.Analysis) bool { return strings.EqualFold(a.Name, obj.Name) }); j >= 0 {
		t.Analysis, t.IsAnalysis = all[j], true
		t.DependsOn = all[j].DependsOn
	}
	t.Kind = KindOf(obj.Engine, t.IsSource, t.IsAnalysis)
	t.UsedBy = UsedBy(all, obj.Name)
	cubes, err := c.CubesUsing(ctx, access, obj.Name)
	if err != nil {
		return Table{}, err
	}
	for _, cb := range cubes {
		t.UsedBy = append(t.UsedBy, "cube "+cb)
	}
	if t.IsAnalysis && t.Analysis.CubeID.Valid {
		if cb, err := c.cubes.Get(ctx, access.WorkspaceID(), t.Analysis.CubeID.Int64); err == nil {
			t.Cube = cb.Name
		}
	}
	if obj.Engine == EngineMacro {
		// A table macro lists no columns: describe a call with typed NULLs (an analysis's parameter
		// types) or untyped ones (a macro made with raw SQL).
		call := macroCall(obj, t.Analysis.SQL)
		err = c.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
			t.Columns, err = describe(ctx, ses, "SELECT * FROM "+call)
			return err
		})
		if err != nil {
			if !t.IsAnalysis {
				t.Columns = []Column{} // a raw macro we can't call without values
				return t, nil
			}
			return Table{}, fmt.Errorf("describe %s: %w", obj.Name, duckError(err))
		}
	}
	notes, err := c.notes.Of(ctx, access.WorkspaceID(), obj.Name)
	if err != nil {
		return Table{}, err
	}
	annotate(&t, notes)
	if obj.Engine == EngineTable {
		if t.Editable, err = c.IsReference(ctx, access.WorkspaceID(), obj.Name); err != nil {
			return Table{}, err
		}
	}
	return t, nil
}

// annotate puts a table's notes on it and its columns. A note on a column the table no longer has is
// kept but not shown: a replaced import may bring the column back.
func annotate(t *Table, notes []entities.TableNote) {
	for _, n := range notes {
		if n.Column == "" {
			t.Description = n.Description
			continue
		}
		for i := range t.Columns {
			if strings.EqualFold(t.Columns[i].Name, n.Column) {
				t.Columns[i].Description = n.Description
			}
		}
	}
}

// macroCall reads a table macro with NULL arguments.
func macroCall(obj object, analysisSQL string) string {
	if params := query.Placeholders(analysisSQL); len(params) == obj.Params && len(params) > 0 {
		return query.Call(obj.Name, params, false)
	}
	args := make([]string, obj.Params)
	for i := range args {
		args[i] = "NULL"
	}
	return duck.Ident(obj.Name) + "(" + strings.Join(args, ", ") + ")"
}

// columns are a table's or view's columns, in order.
func columns(ctx context.Context, ses *duck.Session, name string) ([]Column, error) {
	rows, err := ses.Query(ctx, `SELECT column_name, data_type FROM duckdb_columns()
		WHERE database_name = current_database() AND schema_name = 'main' AND table_name = ? ORDER BY column_index`, name)
	if err != nil {
		return nil, err
	}
	return scanColumns(rows)
}

// describe is the result columns of a query (DESCRIBE: nothing runs).
func describe(ctx context.Context, ses *duck.Session, sqlText string) ([]Column, error) {
	rows, err := ses.Query(ctx, "DESCRIBE "+duck.WithoutTerminator(sqlText))
	if err != nil {
		return nil, err
	}
	return scanColumns(rows)
}

// scanColumns reads name and type from the first two columns of each row.
func scanColumns(rows *sql.Rows) ([]Column, error) {
	defer func() { _ = rows.Close() }()
	n, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	cols := []Column{}
	for rows.Next() {
		var c Column
		dest := make([]any, len(n))
		dest[0], dest[1] = &c.Name, &c.Type
		for i := 2; i < len(dest); i++ {
			dest[i] = new(any)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// Delete drops a table, view, macro or analysis. Refused (conflict, naming them) while analyses use
// it, unless cascade: then those analyses, and everything built on them, are dropped first. Returns
// what was dropped, deepest first.
func (c *Catalog) Delete(ctx context.Context, access entities.WorkspaceAccess, name string, cascade bool) ([]string, error) {
	return c.delete(ctx, access, name, cascade, false)
}

// DeleteOwned drops a cube's pre-aggregation table: only the cube service, reconciling the cube's
// YAML, may.
func (c *Catalog) DeleteOwned(ctx context.Context, access entities.WorkspaceAccess, name string) error {
	_, err := c.delete(ctx, access, name, false, true)
	return err
}

func (c *Catalog) delete(ctx context.Context, access entities.WorkspaceAccess, name string, cascade, owned bool) ([]string, error) {
	if err := requireEditor(access); err != nil {
		return nil, err
	}
	objs, err := c.objects(ctx, access)
	if err != nil {
		return nil, err
	}
	obj, ok := find(objs, name)
	if !ok {
		return nil, apperr.NotFound("No table named '%s'", name)
	}
	name = obj.Name
	if obj.System {
		return nil, apperr.Conflict("'%s' is the entity registry's copy, rebuilt from the registry: change the registry instead (workbench entities)", name)
	}
	all, err := c.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	if a, ok := findAnalysis(all, name); ok && a.CubeID.Valid && !owned {
		return nil, apperr.Conflict("'%s' is a cube's pre-aggregation: remove it from the cube's YAML instead", a.Name)
	}
	order := downstream(name, all)
	// Cubes are never dropped along: their YAML would silently stop working.
	for _, n := range append(slices.Clone(order), name) {
		cubes, err := c.CubesUsing(ctx, access, n)
		if err != nil {
			return nil, err
		}
		if len(cubes) > 0 {
			return nil, apperr.Conflict("'%s' is read by cube %s. Change or delete the cube first.", n, strings.Join(cubes, ", "))
		}
		if a, ok := findAnalysis(all, n); ok && a.CubeID.Valid && n != name {
			return nil, apperr.Conflict("'%s' is used by the cube pre-aggregation '%s'. Change the cube first.", name, n)
		}
	}
	if len(order) > 0 && !cascade {
		users := slices.Clone(order)
		slices.Reverse(users)
		those, their := "it", "its"
		if len(users) > 1 {
			those, their = "those", "their"
		}
		return nil, apperr.Conflict("'%s' is used by %s. Delete %s too, or change %s SQL first.",
			name, strings.Join(users, ", "), those, their)
	}
	order = append(order, name)
	err = c.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		for _, n := range order {
			// Every object of that name: a table and a macro may share one.
			for _, o := range objs {
				if !strings.EqualFold(o.Name, n) {
					continue
				}
				if _, err := ses.Exec(ctx, dropSQL(o.Engine, o.Name)); err != nil {
					return duckError(err)
				}
			}
			// Dropped: forget it even if the caller has gone.
			if err := c.forget(context.WithoutCancel(ctx), access, n); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return order, nil
}

// rollupOwners maps each cube pre-aggregation table (lowercased) to its cube's name.
func (c *Catalog) rollupOwners(ctx context.Context, access entities.WorkspaceAccess) (map[string]string, error) {
	cubes, err := c.cubes.List(ctx, access.WorkspaceID())
	if err != nil || len(cubes) == 0 {
		return map[string]string{}, err
	}
	names := map[int64]string{}
	for _, cb := range cubes {
		names[cb.ID] = cb.Name
	}
	all, err := c.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, a := range all {
		if a.CubeID.Valid {
			out[strings.ToLower(a.Name)] = names[a.CubeID.Int64]
		}
	}
	return out, nil
}

// findAnalysis is the analysis of all called name (any case).
func findAnalysis(all []entities.Analysis, name string) (entities.Analysis, bool) {
	i := slices.IndexFunc(all, func(a entities.Analysis) bool { return strings.EqualFold(a.Name, name) })
	if i < 0 {
		return entities.Analysis{}, false
	}
	return all[i], true
}

// dropSQL drops an object of the given engine, if it exists.
func dropSQL(engine, name string) string {
	switch engine {
	case EngineView:
		return "DROP VIEW IF EXISTS " + duck.Ident(name)
	case EngineMacro:
		return "DROP MACRO TABLE IF EXISTS " + duck.Ident(name)
	}
	return "DROP TABLE IF EXISTS " + duck.Ident(name)
}

// forget deletes the metadata of a dropped table.
func (c *Catalog) forget(ctx context.Context, access entities.WorkspaceAccess, name string) error {
	// A later table of the same name must not inherit the notes.
	if err := c.notes.DeleteTable(ctx, access.WorkspaceID(), name); err != nil {
		return err
	}
	if err := c.refs.Delete(ctx, access.WorkspaceID(), name); err != nil {
		return err
	}
	if err := c.deleteTracked(ctx, access.WorkspaceID(), name); err != nil {
		return err
	}
	if a, err := c.analyses.ByName(ctx, access.WorkspaceID(), name); err == nil {
		if err := c.analyses.Delete(ctx, a.ID); err != nil {
			return err
		}
	} else if !errors.Is(err, entities.ErrNotFound) {
		return err
	}
	if d, err := c.sources.ByTable(ctx, access.WorkspaceID(), name); err == nil {
		return c.sources.Delete(ctx, d.ID)
	} else if !errors.Is(err, entities.ErrNotFound) {
		return err
	}
	return nil
}

// Copies are the table analyses built on name, directly or not, deepest first: snapshots that keep
// their old rows when name's rows change, until they are refreshed. Views read name afresh and aren't
// included. Cube pre-aggregations are table analyses, so they are.
func (c *Catalog) Copies(ctx context.Context, access entities.WorkspaceAccess, name string) ([]string, error) {
	all, err := c.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range downstream(name, all) {
		if i := slices.IndexFunc(all, func(a entities.Analysis) bool { return strings.EqualFold(a.Name, n) }); i >= 0 &&
			all[i].Materialization == entities.MaterializeTable {
			out = append(out, all[i].Name)
		}
	}
	return out, nil
}

// downstream is every analysis built on name, directly or not, deepest first (dependents of
// dependents come before what they depend on). name itself isn't included.
func downstream(name string, all []entities.Analysis) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(n string)
	walk = func(n string) {
		if seen[strings.ToLower(n)] {
			return
		}
		seen[strings.ToLower(n)] = true
		for _, a := range all {
			if slices.ContainsFunc(a.DependsOn, func(d string) bool { return strings.EqualFold(d, n) }) {
				walk(a.Name)
			}
		}
		out = append(out, n)
	}
	walk(name)
	return out[:len(out)-1]
}

// Kinds is the kind of every workspace table, for table lists.
func (c *Catalog) Kinds(ctx context.Context, access entities.WorkspaceAccess) (map[string]Kind, error) {
	objs, err := c.objects(ctx, access)
	if err != nil {
		return nil, err
	}
	srcList, err := c.sources.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	all, err := c.analyses.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	src, an := map[string]bool{}, map[string]bool{}
	for _, d := range srcList {
		src[strings.ToLower(d.TableName)] = true
	}
	for _, a := range all {
		an[strings.ToLower(a.Name)] = true
	}
	out := make(map[string]Kind, len(objs))
	for _, o := range objs {
		if _, ok := out[o.Name]; ok && o.Engine == EngineMacro {
			continue // a table or view of the same name comes first
		}
		out[o.Name] = KindOf(o.Engine, src[strings.ToLower(o.Name)], an[strings.ToLower(o.Name)])
	}
	return out, nil
}

// KindOf is what a table is: an analysis, else an import, else a view (views and table macros) or
// table by its engine.
func KindOf(engine string, isSource, isAnalysis bool) Kind {
	switch {
	case isAnalysis:
		return KindAnalysis
	case isSource:
		return KindSource
	case engine == EngineView || engine == EngineMacro:
		return KindView
	}
	return KindTable
}

// objects lists the workspace database (without rebuild leftovers), by name.
func (c *Catalog) objects(ctx context.Context, access entities.WorkspaceAccess) ([]object, error) {
	var out []object
	err := c.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		var err error
		out, err = listObjects(ctx, ses)
		return err
	})
	return out, err
}

// objectsSQL lists the tables, views and table macros of the workspace's own schema.
const objectsSQL = `
SELECT table_name, 'Table', estimated_size, 0, coalesce(comment, '') FROM duckdb_tables()
	WHERE database_name = current_database() AND schema_name = 'main' AND NOT internal AND NOT temporary
UNION ALL
SELECT view_name, 'View', NULL::BIGINT, 0, '' FROM duckdb_views()
	WHERE database_name = current_database() AND schema_name = 'main' AND NOT internal AND NOT temporary
UNION ALL
SELECT function_name, 'Macro', NULL::BIGINT, max(len(parameters)), '' FROM duckdb_functions()
	WHERE function_type = 'table_macro' AND NOT internal AND database_name = current_database() AND schema_name = 'main'
	GROUP BY function_name
ORDER BY 1, 2`

func listObjects(ctx context.Context, ses *duck.Session) ([]object, error) {
	rows, err := ses.Query(ctx, objectsSQL)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []object
	for rows.Next() {
		var o object
		var n sql.NullInt64
		var comment string
		if err := rows.Scan(&o.Name, &o.Engine, &n, &o.Params, &comment); err != nil {
			return nil, fmt.Errorf("list tables: %w", err)
		}
		o.System = o.Engine == EngineTable && workspace.IsRegistryCopy(o.Name, comment)
		if strings.HasSuffix(strings.ToLower(o.Name), workspace.TempSuffix) {
			continue
		}
		o.Rows = null.NewInt(n.Int64, n.Valid)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	return out, nil
}

// duckError is a DuckDB failure as a caller-facing error (its first line); other errors pass.
func duckError(err error) error {
	var de *duck.Error
	if errors.As(err, &de) {
		return apperr.Invalid("%s", de.FirstLine())
	}
	return err
}

// requireEditor refuses viewers: changing the workspace's objects runs as the server, so the role is
// checked here too, not only by the caller.
func requireEditor(access entities.WorkspaceAccess) error {
	if workspace.SQLAccess(access) == duck.ReadOnly {
		return apperr.Forbidden("Only editors can change the workspace's tables")
	}
	return nil
}
