package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
)

// Macro is a scalar macro of the workspace database (CREATE MACRO): a shared function such as
// yoy(a, b), called inside expressions. Table macros are tables to the catalog (parameterized
// analyses), not functions.
type Macro struct {
	Name string
	// One per overload, fewest parameters first.
	Signatures []MacroSignature
	// The macro's note; "" when it has none.
	Description string
	// The analyses whose SQL calls it.
	UsedBy []string
	// The notebooks with a SQL cell that calls it, by title.
	Notebooks []string
}

// MacroSignature is one overload of a macro.
type MacroSignature struct {
	Params []string
	// The expression it expands to, as DuckDB prints it.
	Definition string
}

// MacroLibrary lists a workspace's macros with their notes and the analyses that call them, so a
// workspace can keep a reviewed set of shared functions.
type MacroLibrary struct {
	engine   *duck.Engine
	analyses domain.AnalysisRepo
	cells    domain.CellRepo
	notes    domain.MacroNoteRepo
}

// NewMacroLibrary reads macros from workspace databases, and their callers from analyses and notebook
// SQL cells.
func NewMacroLibrary(engine *duck.Engine, analyses domain.AnalysisRepo, cells domain.CellRepo, notes domain.MacroNoteRepo) *MacroLibrary {
	return &MacroLibrary{engine: engine, analyses: analyses, cells: cells, notes: notes}
}

// macrosSQL lists the scalar macros of the workspace's own schema, one row per overload: every one, or
// those called one of names (any case).
func macrosSQL(names []string) string {
	filter := ""
	if names != nil {
		lits := make([]string, len(names))
		for i, n := range names {
			lits[i] = duck.String(strings.ToLower(strings.TrimSpace(n)))
		}
		filter = " AND lower(function_name) IN (" + strings.Join(lits, ", ") + ")"
		if len(names) == 0 {
			filter = " AND false"
		}
	}
	return `SELECT function_name, parameters, coalesce(macro_definition, '') FROM duckdb_functions()
	WHERE function_type = 'macro' AND NOT internal AND database_name = current_database() AND schema_name = 'main'` +
		filter + `
	ORDER BY lower(function_name), len(parameters)`
}

// List is every macro of the workspace, by name. Which analyses and notebooks call each is read from
// their parse trees (nothing runs), so it holds for SQL written before the macro existed too. Cubes
// aren't searched.
func (l *MacroLibrary) List(ctx context.Context, access entities.WorkspaceAccess) ([]Macro, error) {
	return l.read(ctx, access, nil)
}

// Get is the macro called name (any case), as List has it, or not found. Only that macro is read, and
// only calls to it are looked for.
func (l *MacroLibrary) Get(ctx context.Context, access entities.WorkspaceAccess, name string) (Macro, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Macro{}, apperr.Invalid("name is required")
	}
	found, err := l.read(ctx, access, []string{name})
	if err != nil {
		return Macro{}, err
	}
	if len(found) == 0 {
		return Macro{}, apperr.NotFound("No macro named '%s'", name)
	}
	return found[0], nil
}

// read is the macros called one of names (nil: every macro), with their notes and callers. The
// analyses and notebook cells are read only when there's a macro to look for.
func (l *MacroLibrary) read(ctx context.Context, access entities.WorkspaceAccess, names []string) ([]Macro, error) {
	var out []Macro
	err := l.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		var err error
		if out, err = listMacros(ctx, ses, names); err != nil || len(out) == 0 {
			return err
		}
		all, err := l.analyses.List(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		cells, err := l.cells.SQLInWorkspace(ctx, access.WorkspaceID())
		if err != nil {
			return err
		}
		var database string
		if err := ses.QueryRow(ctx, "SELECT current_database()", nil, &database); err != nil {
			return err
		}
		index := map[string]int{}
		for i, m := range out {
			index[strings.ToLower(m.Name)] = i
		}
		calls := func(sql string) ([]int, error) {
			var tree string
			// Only parsed: json_serialize_sql never runs the SQL it's given.
			if err := ses.QueryRow(ctx, "SELECT CAST(json_serialize_sql("+duck.String(query.WithDefaults(sql))+") AS VARCHAR)", nil, &tree); err != nil {
				return nil, err
			}
			names, err := functionCalls(tree, database)
			var found []int
			for _, n := range names {
				if i, ok := index[n]; ok {
					found = append(found, i)
				}
			}
			return found, err
		}
		for _, a := range all {
			found, err := calls(a.SQL)
			if err != nil {
				return fmt.Errorf("analysis %s: %w", a.Name, err)
			}
			for _, i := range found {
				out[i].UsedBy = append(out[i].UsedBy, a.Name)
			}
		}
		for _, c := range cells {
			found, err := calls(c.SQL)
			if err != nil {
				return fmt.Errorf("notebook %s: %w", c.Notebook, err)
			}
			for _, i := range found {
				if !slices.Contains(out[i].Notebooks, c.Notebook) {
					out[i].Notebooks = append(out[i].Notebooks, c.Notebook)
				}
			}
		}
		return nil
	})
	if err != nil || len(out) == 0 {
		return out, err
	}
	notes, err := l.notes.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	for _, n := range notes {
		if i := slices.IndexFunc(out, func(m Macro) bool { return strings.EqualFold(m.Name, n.Macro) }); i >= 0 {
			out[i].Description = n.Description
		}
	}
	return out, nil
}

// listMacros reads the macros called one of names (nil: every macro), grouping overloads under one
// name.
func listMacros(ctx context.Context, ses *duck.Session, names []string) ([]Macro, error) {
	rows, err := ses.Query(ctx, macrosSQL(names))
	if err != nil {
		return nil, fmt.Errorf("list macros: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Macro{}
	for rows.Next() {
		var name, def string
		var params []any
		if err := rows.Scan(&name, &params, &def); err != nil {
			return nil, fmt.Errorf("list macros: %w", err)
		}
		sig := MacroSignature{Params: make([]string, len(params)), Definition: def}
		for i, p := range params {
			sig.Params[i] = fmt.Sprint(p)
		}
		if n := len(out); n > 0 && strings.EqualFold(out[n-1].Name, name) {
			out[n-1].Signatures = append(out[n-1].Signatures, sig)
			continue
		}
		out = append(out, Macro{Name: name, Signatures: []MacroSignature{sig}, UsedBy: []string{}, Notebooks: []string{}})
	}
	return out, rows.Err()
}

// SetNote sets the note on a macro, or deletes it when description is blank. The macro must exist.
func (l *MacroLibrary) SetNote(ctx context.Context, access entities.WorkspaceAccess, name, description string) (Macro, error) {
	if err := requireEditor(access); err != nil {
		return Macro{}, err
	}
	description = strings.TrimSpace(description)
	if n := utf8.RuneCountInString(description); n > maxNoteChars {
		return Macro{}, apperr.Invalid("A note can have at most %d characters (this one has %d)", maxNoteChars, n)
	}
	var m Macro
	err := l.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		found, err := listMacros(ctx, ses, []string{name})
		if err == nil && len(found) == 0 {
			err = apperr.NotFound("No macro named '%s'", strings.TrimSpace(name))
		}
		if err == nil {
			m = found[0]
		}
		return err
	})
	if err != nil {
		return Macro{}, err
	}
	if description == "" {
		err = l.notes.Delete(ctx, access.WorkspaceID(), m.Name)
	} else {
		err = l.notes.Put(ctx, entities.MacroNote{
			WorkspaceID: access.WorkspaceID(), Macro: m.Name, Description: description,
			UpdatedBy: null.NewInt(access.UserID, access.UserID != 0), UpdatedAt: entities.Now(),
		})
	}
	if err != nil {
		return Macro{}, err
	}
	return l.Get(ctx, access, m.Name)
}

// PruneNotes deletes the notes on macros the workspace no longer has. DuckDB tells nobody when a macro
// is dropped (DROP MACRO, from wherever SQL runs), so this runs after each write to the workspace's
// database and checks only the noted names. A macro replaced with CREATE OR REPLACE is never missing,
// so its note stays. A note saved after the check began is kept: its macro was there to save it on.
func (l *MacroLibrary) PruneNotes(ctx context.Context, workspaceID int64) error {
	began := entities.Now()
	notes, err := l.notes.List(ctx, workspaceID)
	if err != nil || len(notes) == 0 {
		return err
	}
	names := make([]string, len(notes))
	for i, n := range notes {
		names[i] = n.Macro
	}
	var exist []Macro
	err = l.engine.Session(ctx, workspaceID, duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		exist, err = listMacros(ctx, ses, names)
		return err
	})
	if err != nil {
		return err
	}
	for _, n := range notes {
		if !slices.ContainsFunc(exist, func(m Macro) bool { return strings.EqualFold(m.Name, n.Macro) }) {
			if err := l.notes.DeleteUnchangedSince(ctx, workspaceID, n.Macro, began); err != nil {
				return err
			}
		}
	}
	return nil
}

// functionCalls are the functions a json_serialize_sql tree calls in the workspace's own schema
// (unqualified, main.f or <database>.main.f), lowercased, each once, in name order. A tree DuckDB
// couldn't parse calls nothing.
func functionCalls(tree, database string) ([]string, error) {
	var s serialized
	if err := json.Unmarshal([]byte(tree), &s); err != nil {
		return nil, fmt.Errorf("read the parse tree: %w", err)
	}
	if s.Error {
		return nil, nil
	}
	seen := map[string]bool{}
	var walk func(n any)
	walk = func(n any) {
		switch x := n.(type) {
		case map[string]any:
			if x["class"] == "FUNCTION" {
				name, _ := x["function_name"].(string)
				sch, _ := x["schema"].(string)
				cat, _ := x["catalog"].(string)
				if name != "" && ownSchema(tableRef{catalog: cat, schema: sch, name: name}, database) {
					seen[strings.ToLower(name)] = true
				}
			}
			for _, v := range x {
				walk(v)
			}
		case []any:
			for _, v := range x {
				walk(v)
			}
		}
	}
	for _, st := range s.Statements {
		var root any
		if err := json.Unmarshal(st, &root); err != nil {
			return nil, fmt.Errorf("read the parse tree: %w", err)
		}
		walk(root)
	}
	return slices.Sorted(maps.Keys(seen)), nil
}
