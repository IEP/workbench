// Package analysis holds named analyses (SQL saved as a view, a table or a table macro in the workspace
// database) and the catalog of everything in a workspace database: what each object is, what depends
// on what, and column profiles.
package analysis

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
)

var trailing = regexp.MustCompile(`[;\s]+$`)

// notAnalysis prefixes why SQL was refused as an analysis; dependents' warnings strip it.
const notAnalysis = "The SQL doesn't work as an analysis: "

// checkTimeout bounds a dependency check: parsing and binding, nothing runs.
const checkTimeout = 30 * time.Second

// Found is what a SELECT reads directly.
type Found struct {
	// Workspace tables, views and parameterized analyses (table macros), as the catalog names them.
	Tables []string
	// Other table functions (read_csv, range…).
	Functions []string
}

// Dependencies finds a SELECT's direct dependencies from DuckDB's parse tree (json_serialize_sql):
// views are not expanded, CTE names aren't tables, subqueries anywhere count. It also validates the
// SQL: one SELECT that changes nothing (no INSERT/UPDATE/DELETE inside WITH), reading only this
// workspace, whose tables and columns exist — before any DDL.
type Dependencies struct {
	engine *duck.Engine
}

// NewDependencies checks SQL in the caller's workspace database.
func NewDependencies(engine *duck.Engine) *Dependencies {
	return &Dependencies{engine: engine}
}

// Normalize strips trailing semicolons and whitespace: an analysis is a single SELECT.
func Normalize(sql string) string {
	return trailing.ReplaceAllString(strings.TrimSpace(sql), "")
}

// Of checks sql in the workspace and returns what it reads.
func (d *Dependencies) Of(ctx context.Context, access entities.WorkspaceAccess, sql string) (Found, error) {
	// Placeholders ({p:Type}) need values to parse and bind: typed NULLs stand in.
	bound := query.WithDefaults(sql)
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	var found Found
	err := d.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		var tree, database string
		if err := ses.QueryRow(ctx, "SELECT CAST(json_serialize_sql("+duck.String(bound)+") AS VARCHAR), current_database()", nil, &tree, &database); err != nil {
			return err
		}
		objs, err := listObjects(ctx, ses)
		if err != nil {
			return err
		}
		if found, err = parseTree(tree, database, objs); err != nil {
			return err
		}
		isQuery, err := ses.IsQuery(bound)
		if err != nil {
			return notAnalysisError(err)
		}
		if !isQuery {
			return apperr.Invalid("%sonly a SELECT can be saved as an analysis", notAnalysis)
		}
		// Binding surfaces unknown tables and columns; nothing runs.
		if _, err := describe(ctx, ses, "SELECT * FROM "+duck.Subquery(bound)); err != nil {
			return notAnalysisError(err)
		}
		return nil
	})
	return found, err
}

// notAnalysisError explains why DuckDB refused the SQL; other errors pass.
func notAnalysisError(err error) error {
	var de *duck.Error
	if errors.As(err, &de) {
		return apperr.Invalid("%s%s", notAnalysis, de.FirstLine())
	}
	if e, ok := apperr.As(err); ok && e.Kind != apperr.KindInternal {
		return apperr.Invalid("%s%s", notAnalysis, e.Msg)
	}
	return err
}

// serialized is json_serialize_sql's answer.
type serialized struct {
	Error        bool              `json:"error"`
	ErrorMessage string            `json:"error_message"`
	Statements   []json.RawMessage `json:"statements"`
}

// queryNodes are the parse-tree query nodes of a read: anything else (INSERT_QUERY_NODE,
// UPDATE_QUERY_NODE, DELETE_QUERY_NODE, …) changes data, even inside a SELECT's WITH.
var queryNodes = map[string]bool{
	"SELECT_NODE": true, "SET_OPERATION_NODE": true, "RECURSIVE_CTE_NODE": true, "CTE_NODE": true,
}

// parseTree reads the tables and table functions of a json_serialize_sql tree. database is the
// workspace's catalog name; objs its objects, to name what's found as the catalog does and to tell
// parameterized analyses (table macros) from other table functions.
func parseTree(tree, database string, objs []object) (Found, error) {
	var s serialized
	if err := json.Unmarshal([]byte(tree), &s); err != nil {
		return Found{}, fmt.Errorf("read the parse tree: %w", err)
	}
	if s.Error {
		return Found{}, apperr.Invalid("%s%s", notAnalysis, firstLine(s.ErrorMessage))
	}
	if len(s.Statements) != 1 {
		return Found{}, apperr.Invalid("%san analysis is one SELECT statement", notAnalysis)
	}
	var root any
	dec := json.NewDecoder(strings.NewReader(string(s.Statements[0])))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return Found{}, fmt.Errorf("read the parse tree: %w", err)
	}

	w := walker{ctes: map[string]bool{}}
	w.collectCTEs(root)
	if w.err != nil {
		return Found{}, w.err
	}
	w.walk(root)
	byPosition := func(a, b tableRef) int { return cmp.Compare(a.at, b.at) }
	slices.SortStableFunc(w.tables, byPosition)
	slices.SortStableFunc(w.functions, byPosition)

	canonical, macros := map[string]string{}, map[string]string{}
	for _, o := range objs {
		k := strings.ToLower(o.Name)
		if o.Engine == EngineMacro {
			macros[k] = o.Name
		} else {
			canonical[k] = o.Name
		}
	}
	f := Found{Tables: []string{}, Functions: []string{}}
	seenT, seenF := map[string]bool{}, map[string]bool{}
	addTable := func(name string) {
		if !seenT[strings.ToLower(name)] {
			seenT[strings.ToLower(name)] = true
			f.Tables = append(f.Tables, name)
		}
	}
	for _, r := range w.tables {
		if !ownSchema(r, database) {
			return Found{}, apperr.Invalid("Analyses can only read tables of this workspace (found %s)", r.qualified())
		}
		if r.catalog == "" && r.schema == "" && w.ctes[strings.ToLower(r.name)] {
			continue // a CTE, not a table
		}
		if n, ok := canonical[strings.ToLower(r.name)]; ok {
			addTable(n)
		} else {
			addTable(r.name) // unknown: binding refuses it
		}
	}
	for _, r := range w.functions {
		fn := r.name
		if n, ok := macros[strings.ToLower(fn)]; ok {
			addTable(n) // a parameterized analysis (or another table macro of the workspace)
			continue
		}
		if !seenF[strings.ToLower(fn)] {
			seenF[strings.ToLower(fn)] = true
			f.Functions = append(f.Functions, fn)
		}
	}
	return f, nil
}

// tableRef is a BASE_TABLE reference of the parse tree.
type tableRef struct {
	catalog, schema, name string
	// Position in the SQL; unknown positions sort last.
	at uint64
}

// location is a node's query_location (DuckDB reports unknown as the largest uint64).
func location(x map[string]any) uint64 {
	n, ok := x["query_location"].(json.Number)
	if !ok {
		return math.MaxUint64
	}
	v, err := strconv.ParseUint(n.String(), 10, 64)
	if err != nil {
		return math.MaxUint64
	}
	return v
}

func (r tableRef) qualified() string {
	var parts []string
	for _, p := range []string{r.catalog, r.schema, r.name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ".")
}

// ownSchema says whether a reference is to the workspace's own tables: unqualified, main.t,
// <database>.t or <database>.main.t.
func ownSchema(r tableRef, database string) bool {
	switch {
	case r.catalog == "" && r.schema == "":
		return true
	case r.catalog == "":
		return strings.EqualFold(r.schema, "main") || strings.EqualFold(r.schema, database)
	}
	return strings.EqualFold(r.catalog, database) && (r.schema == "" || strings.EqualFold(r.schema, "main"))
}

// walker visits a whole parse tree: CTE bodies, subqueries in any clause, joins, set operations.
type walker struct {
	ctes      map[string]bool
	tables    []tableRef
	functions []tableRef
	err       error
}

// collectCTEs gathers every CTE name of the tree (any scope) and refuses data-changing query nodes.
func (w *walker) collectCTEs(n any) {
	switch x := n.(type) {
	case map[string]any:
		if t, ok := x["type"].(string); ok && strings.HasSuffix(t, "_NODE") && !queryNodes[t] && w.err == nil {
			w.err = apperr.Invalid("%san analysis can't change data (found %s inside the query)", notAnalysis,
				strings.TrimSuffix(strings.TrimSuffix(t, "_NODE"), "_QUERY"))
		}
		if m, ok := x["cte_map"].(map[string]any); ok {
			if list, ok := m["map"].([]any); ok {
				for _, e := range list {
					if entry, ok := e.(map[string]any); ok {
						if k, ok := entry["key"].(string); ok {
							w.ctes[strings.ToLower(k)] = true
						}
					}
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			w.collectCTEs(x[k])
		}
	case []any:
		for _, v := range x {
			w.collectCTEs(v)
		}
	}
}

// walk gathers BASE_TABLE and TABLE_FUNCTION references.
func (w *walker) walk(n any) {
	switch x := n.(type) {
	case map[string]any:
		switch x["type"] {
		case "BASE_TABLE":
			name, _ := x["table_name"].(string)
			cat, _ := x["catalog_name"].(string)
			sch, _ := x["schema_name"].(string)
			w.tables = append(w.tables, tableRef{catalog: cat, schema: sch, name: name, at: location(x)})
		case "TABLE_FUNCTION":
			if fn, ok := x["function"].(map[string]any); ok {
				if name, ok := fn["function_name"].(string); ok && name != "" {
					w.functions = append(w.functions, tableRef{name: name, at: location(x)})
				}
			}
		}
		// Sorted keys, then sorted by position in the SQL: the same SQL always gives the same order.
		for _, k := range slices.Sorted(maps.Keys(x)) {
			w.walk(x[k])
		}
	case []any:
		for _, v := range x {
			w.walk(v)
		}
	}
}

// firstLine is a message without the position marker and hints DuckDB adds on later lines.
func firstLine(msg string) string {
	m := strings.TrimSpace(msg)
	if i := strings.IndexByte(m, '\n'); i > 0 {
		return strings.TrimSpace(m[:i])
	}
	return m
}

// Check is Of for SELECTs the server generates from something else (a cube): its errors say what's
// wrong without calling the SQL an analysis.
func (d *Dependencies) Check(ctx context.Context, access entities.WorkspaceAccess, sql string) (Found, error) {
	found, err := d.Of(ctx, access, sql)
	if e, ok := apperr.As(err); ok && e.Kind == apperr.KindInvalid {
		return found, apperr.Invalid("%s", strings.TrimPrefix(e.Msg, notAnalysis))
	}
	return found, err
}

// Read is a name a SELECT reads, lowercased, and the byte offset of its first use in the SQL parsed
// (-1 when DuckDB doesn't say).
type Read struct {
	Name string
	At   int
}

// Reads is what one SELECT's parse tree (json_serialize_sql) reads by bare name: the unqualified
// tables, each once, in order of first use, without its own CTEs. ctes are those CTE names
// (any scope). ok is false when the tree isn't one SELECT that changes nothing: DuckDB couldn't parse
// it (or it isn't a SELECT), or it holds several statements.
func Reads(tree string) (reads []Read, ctes []string, ok bool, err error) {
	var s serialized
	if err := json.Unmarshal([]byte(tree), &s); err != nil {
		return nil, nil, false, fmt.Errorf("read the parse tree: %w", err)
	}
	if s.Error || len(s.Statements) != 1 {
		return nil, nil, false, nil
	}
	var root any
	dec := json.NewDecoder(strings.NewReader(string(s.Statements[0])))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, nil, false, fmt.Errorf("read the parse tree: %w", err)
	}
	w := walker{ctes: map[string]bool{}}
	w.collectCTEs(root)
	if w.err != nil {
		return nil, nil, false, nil
	}
	w.walk(root)
	slices.SortStableFunc(w.tables, func(a, b tableRef) int { return cmp.Compare(a.at, b.at) })
	seen := map[string]bool{}
	for _, r := range w.tables {
		k := strings.ToLower(r.name)
		if r.catalog != "" || r.schema != "" || w.ctes[k] || seen[k] {
			continue
		}
		seen[k] = true
		at := -1
		if r.at < math.MaxInt32 {
			at = int(r.at)
		}
		reads = append(reads, Read{Name: k, At: at})
	}
	return reads, slices.Sorted(maps.Keys(w.ctes)), true, nil
}
