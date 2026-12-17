package notebook

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
)

// Cells that build on each other: a SQL cell reads an earlier SQL cell as if it were a table
// (SELECT … FROM revenue_by_region). Before it runs, the cells it reads, and those they read, become
// CTEs of the one statement, so it stays a single read-only SELECT and nothing is stored in between.
//
//   - A SQL cell is read by its name or its key, when that is a plain identifier, in any case.
//   - Only cells above can be read. A name that a cell below has is an error, unless a table has it
//     too (then it's the table, as before). So is a name that more than one cell above has.
//   - A cell's name wins over a table of the same name, for the cells below it. In the cell itself
//     the name is still the table, so a cell named orders can filter the orders table.
//   - The cell runs as sent (the editor's text); the cells it reads, as saved.
//   - A cell with no cell to read runs exactly as written.

// Chains compiles the cells a SQL cell reads into its statement.
type Chains struct {
	engine *duck.Engine
	svc    *Service
}

// NewChains reads cells through svc and parses their SQL in the workspace's database (nothing runs).
func NewChains(engine *duck.Engine, svc *Service) *Chains {
	return &Chains{engine: engine, svc: svc}
}

// CellRead is one earlier cell a cell reads, by the name it uses.
type CellRead struct {
	CellID int64
	Name   string
}

// CellDependencies is what a SQL cell reads of the cells above it, or why it can't.
type CellDependencies struct {
	CellID int64
	Reads  []CellRead
	// Set when a name is ambiguous or names a cell below.
	Error string
}

// Compile is the statement a cell runs: sql (its text as sent) with the cells it reads as CTEs. Only a
// SQL cell is compiled; other kinds (a cube cell's generated SQL) come back as they are.
func (c *Chains) Compile(ctx context.Context, access entities.WorkspaceAccess, cellID int64, sql string) (string, error) {
	cells, i, err := c.around(ctx, access, cellID, sql)
	if err != nil || cells == nil {
		return sql, err
	}
	var out string
	err = c.withChain(ctx, access, cells, func(ch *chain) error {
		var cerr error
		out, cerr = ch.compile(i)
		return cerr
	})
	return out, err
}

// Reads names the earlier cells sql reads when it is cell cellID's text ("cell 12 (revenue)"), for
// analysis.CellReads: SQL saved as an analysis reads tables only, so those names would mean something
// else there. A name that can't be resolved (ambiguous, or a cell below) is an invalid error.
func (c *Chains) Reads(ctx context.Context, access entities.WorkspaceAccess, cellID int64, sql string) ([]string, error) {
	cells, i, err := c.around(ctx, access, cellID, sql)
	if err != nil || cells == nil {
		return nil, err
	}
	var out []string
	err = c.withChain(ctx, access, cells, func(ch *chain) error {
		links, err := ch.links(i)
		for _, l := range links {
			if s := label(cells[l.cell]); !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return err
	})
	return out, err
}

// around is the notebook of SQL cell cellID with sql as its text, and the cell's index; no cells when
// it isn't a SQL cell or no other cell can be read by name (nothing to resolve).
func (c *Chains) around(ctx context.Context, access entities.WorkspaceAccess, cellID int64, sql string) ([]entities.Cell, int, error) {
	cell, err := c.svc.cells.InWorkspace(ctx, access.WorkspaceID(), cellID)
	if errors.Is(err, entities.ErrNotFound) {
		return nil, 0, apperr.NotFound("Cell not found")
	}
	if err != nil || cell.Kind != entities.CellSQL {
		return nil, 0, err
	}
	cells, err := c.svc.cells.List(ctx, cell.NotebookID)
	if err != nil {
		return nil, 0, err
	}
	i := slices.IndexFunc(cells, func(x entities.Cell) bool { return x.ID == cellID })
	if i < 0 {
		return nil, 0, apperr.NotFound("Cell not found")
	}
	cells[i].Content = sql
	if !hasOthersNamed(cells, i) {
		return nil, 0, nil
	}
	return cells, i, nil
}

// Dependencies are the cells each SQL cell of the notebook reads directly, by position. A cell DuckDB
// can't parse reads nothing.
func (c *Chains) Dependencies(ctx context.Context, access entities.WorkspaceAccess, notebookID int64) ([]CellDependencies, error) {
	cells, err := c.svc.Cells(ctx, access, notebookID)
	if err != nil {
		return nil, err
	}
	out := []CellDependencies{}
	err = c.withChain(ctx, access, cells, func(ch *chain) error {
		for i, cell := range cells {
			if cell.Kind != entities.CellSQL {
				continue
			}
			d := CellDependencies{CellID: cell.ID, Reads: []CellRead{}}
			links, err := ch.links(i)
			if e, ok := apperr.As(err); ok && e.Kind == apperr.KindInvalid {
				d.Error = e.Msg
			} else if err != nil {
				return err
			}
			for _, l := range links {
				d.Reads = append(d.Reads, CellRead{CellID: cells[l.cell].ID, Name: l.name})
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

// ReferableName is the name a cell is read by, "" when it has none: its name, else its key, when it's
// a plain identifier.
func ReferableName(c entities.Cell) string {
	if n := referable(c); len(n) > 0 {
		return n[0]
	}
	return ""
}

// referable are the names other cells read c by, lowercased.
func referable(c entities.Cell) []string {
	if c.Kind != entities.CellSQL {
		return nil
	}
	var out []string
	for _, n := range []string{strings.TrimSpace(c.Name.String), c.Key.String} {
		if duck.IsValidIdentifier(n) && !slices.Contains(out, strings.ToLower(n)) {
			out = append(out, strings.ToLower(n))
		}
	}
	return out
}

// hasOthersNamed says whether a cell other than i can be read by name: if none, there's nothing to
// parse.
func hasOthersNamed(cells []entities.Cell, i int) bool {
	for j, c := range cells {
		if j != i && len(referable(c)) > 0 {
			return true
		}
	}
	return false
}

// withChain runs fn with a chain over cells, parsing in a read-only session of the workspace.
func (c *Chains) withChain(ctx context.Context, access entities.WorkspaceAccess, cells []entities.Cell, fn func(*chain) error) error {
	return c.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		return fn(&chain{
			cells: cells,
			parse: func(sql string) (parsed, error) {
				var tree string
				// Only parsed: json_serialize_sql never runs the SQL it's given.
				if err := ses.QueryRow(ctx, "SELECT CAST(json_serialize_sql("+duck.String(query.WithDefaults(sql))+") AS VARCHAR)", nil, &tree); err != nil {
					return parsed{}, err
				}
				reads, ctes, ok, err := analysis.Reads(tree)
				return parsed{reads: reads, ctes: ctes, ok: ok}, err
			},
			tables: func() (map[string]bool, error) {
				rows, err := ses.Query(ctx, `SELECT DISTINCT lower(table_name) FROM information_schema.tables
				WHERE table_catalog = current_database() AND table_schema = 'main'`)
				if err != nil {
					return nil, err
				}
				defer func() { _ = rows.Close() }()
				out := map[string]bool{}
				for rows.Next() {
					var n string
					if err := rows.Scan(&n); err != nil {
						return nil, err
					}
					out[n] = true
				}
				return out, rows.Err()
			},
		})
	})
}

// parsed is what a cell's SQL reads by bare name, and its own CTE names. ok is false when it isn't
// one SELECT.
type parsed struct {
	reads, ctes []string
	ok          bool
}

// chain resolves the names cells read to the cells above them.
type chain struct {
	cells  []entities.Cell
	parse  func(sql string) (parsed, error)
	tables func() (map[string]bool, error)

	memo     map[int]parsed
	tableSet map[string]bool
}

// link is a name a cell reads and the cell (by index) it is.
type link struct {
	name string
	cell int
}

func (ch *chain) parsedAt(i int) (parsed, error) {
	if p, ok := ch.memo[i]; ok {
		return p, nil
	}
	p, err := ch.parse(ch.cells[i].Content)
	if err != nil {
		return parsed{}, err
	}
	if ch.memo == nil {
		ch.memo = map[int]parsed{}
	}
	ch.memo[i] = p
	return p, nil
}

func (ch *chain) isTable(name string) (bool, error) {
	if ch.tableSet == nil {
		t, err := ch.tables()
		if err != nil {
			return false, err
		}
		ch.tableSet = t
	}
	return ch.tableSet[name], nil
}

// label names a cell in messages: cell 12 (revenue).
func label(c entities.Cell) string {
	if n := strings.TrimSpace(c.Name.String); n != "" {
		return fmt.Sprintf("cell %d (%s)", c.ID, n)
	}
	if c.Key.Valid {
		return fmt.Sprintf("cell %d (%s)", c.ID, c.Key.String)
	}
	return fmt.Sprintf("cell %d", c.ID)
}

// named are the indexes of the SQL cells in [from, to) read by name.
func (ch *chain) named(name string, from, to int) []int {
	var out []int
	for j := from; j < to; j++ {
		if slices.Contains(referable(ch.cells[j]), name) {
			out = append(out, j)
		}
	}
	return out
}

// links are the cells cell i reads directly, in the order its SQL names them.
func (ch *chain) links(i int) ([]link, error) {
	p, err := ch.parsedAt(i)
	if err != nil || !p.ok {
		return nil, err
	}
	var out []link
	for _, name := range p.reads {
		above := ch.named(name, 0, i)
		if len(above) > 1 {
			ids := make([]string, len(above))
			for k, j := range above {
				ids[k] = fmt.Sprint(ch.cells[j].ID)
			}
			return nil, apperr.Invalid("%s reads '%s', but cells %s above it all have that name: rename all but one",
				capital(label(ch.cells[i])), name, strings.Join(ids, ", "))
		}
		if len(above) == 1 {
			out = append(out, link{name: name, cell: above[0]})
			continue
		}
		below := ch.named(name, i+1, len(ch.cells))
		if len(below) == 0 {
			continue
		}
		if table, err := ch.isTable(name); err != nil || table {
			if err != nil {
				return nil, err
			}
			continue
		}
		j := below[0]
		if ch.readsBack(j, i) {
			return nil, apperr.Invalid("%s and %s read each other: a cell can only read cells above it",
				capital(label(ch.cells[i])), label(ch.cells[j]))
		}
		return nil, apperr.Invalid("%s reads '%s', which is %s below it: a cell can only read cells above it (move it up)",
			capital(label(ch.cells[i])), name, label(ch.cells[j]))
	}
	return out, nil
}

// readsBack says whether cell j's SQL names cell i (a cycle when i reads j).
func (ch *chain) readsBack(j, i int) bool {
	p, err := ch.parsedAt(j)
	if err != nil || !p.ok {
		return false
	}
	for _, n := range p.reads {
		if slices.Contains(referable(ch.cells[i]), n) {
			return true
		}
	}
	return false
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// compile is cell i's SQL with every cell it reads, directly or not, as a CTE, in position order: a CTE
// sees only those before it, as a cell sees only the cells above it.
func (ch *chain) compile(i int) (string, error) {
	deps := map[string]int{}
	visited := map[int]bool{}
	var visit func(k int) error
	visit = func(k int) error {
		if visited[k] {
			return nil
		}
		visited[k] = true
		links, err := ch.links(k)
		if err != nil {
			return err
		}
		for _, l := range links {
			src := ch.cells[l.cell]
			if strings.TrimSpace(src.Content) == "" {
				return apperr.Invalid("%s reads %s, which is empty", capital(label(ch.cells[k])), label(src))
			}
			if p, err := ch.parsedAt(l.cell); err != nil {
				return err
			} else if !p.ok {
				return apperr.Invalid("%s reads %s, which isn't one SELECT", capital(label(ch.cells[k])), label(src))
			}
			if prev, ok := deps[l.name]; ok && prev != l.cell {
				return apperr.Invalid("Both %s and %s are read as '%s': rename one", label(ch.cells[prev]), label(src), l.name)
			}
			deps[l.name] = l.cell
			if err := visit(l.cell); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(i); err != nil {
		return "", err
	}
	sql := ch.cells[i].Content
	if len(deps) == 0 {
		return sql, nil
	}
	own := ch.memo[i]
	names := make([]string, 0, len(deps))
	for n := range deps {
		if slices.Contains(own.ctes, n) {
			return "", apperr.Invalid("%s has a CTE named '%s', like %s that a cell it reads reads: rename one",
				capital(label(ch.cells[i])), n, label(ch.cells[deps[n]]))
		}
		names = append(names, n)
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(deps[a], deps[b]), cmp.Compare(a, b)) })
	ctes := make([]string, len(names))
	for k, n := range names {
		ctes[k] = duck.Ident(n) + " AS " + duck.Subquery(ch.cells[deps[n]].Content)
	}
	return withCTEs(strings.Join(ctes, ",\n"), sql), nil
}

// leadingWith matches comments and whitespace, then WITH [RECURSIVE], at the start of a statement.
var leadingWith = regexp.MustCompile(`(?is)^((?:\s|--[^\n]*|/\*.*?\*/)*)with\b((?:\s|--[^\n]*|/\*.*?\*/)+recursive\b)?`)

// withCTEs puts ctes first in sql's WITH clause, or gives it one: the statement stays as written, its
// ORDER BY the outermost. A WITH RECURSIVE statement is wrapped instead, since in its clause a cell
// that reads a table of its own name would read itself.
func withCTEs(ctes, sql string) string {
	m := leadingWith.FindStringSubmatchIndex(sql)
	switch {
	case m == nil:
		return "WITH " + ctes + "\n" + sql
	case m[4] >= 0:
		return "WITH " + ctes + "\nSELECT * FROM " + duck.Subquery(sql)
	}
	return sql[:m[1]] + "\n" + ctes + ",\n" + sql[m[1]:]
}
