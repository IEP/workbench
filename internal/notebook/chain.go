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
//   - A table wins over a cell of the same name: a name that a workspace table or view has reads it,
//     as it did before cells could be read, and the cells of that name above are reported (Shadowed),
//     never read. Rename the cell to read it.
//   - Only cells above can be read. A name that a cell below has is an error, and so is a name that
//     more than one cell above has, unless a table has it (then it's the table).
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
	// Names it reads that cells above have but a table (or view) has too: it reads the table.
	Shadowed []Shadowed
	// Its own names that a table has too: cells below that read them read the table.
	Conflicts []NameConflict
}

// Shadowed is a name a cell reads that is a workspace table (or view) and the name of cells
// above it: the table is read, not those cells.
type Shadowed struct {
	Name string
	// table or view.
	Kind  string
	Cells []int64
	// Where the name is first read in the cell's SQL: bytes [At, End); At is -1 when unknown.
	At, End int
	Message string
}

// NameConflict is a name a SQL cell is read by that a workspace table (or view) has too.
type NameConflict struct {
	Name, Kind string
	// The SQL cells below that read the name: they read the table.
	ReadBy []int64
}

// Compile is the statement a cell runs: sql (its text as sent) with the cells it reads as CTEs. Only a
// SQL cell is compiled; other kinds (a cube cell's generated SQL) come back as they are.
func (c *Chains) Compile(ctx context.Context, access entities.WorkspaceAccess, cellID int64, sql string) (string, error) {
	out, _, err := c.CompileShadowed(ctx, access, cellID, sql)
	return out, err
}

// CompileShadowed is Compile, and the names sql reads that are tables but also cells above (it reads
// the tables), even when it can't be compiled.
func (c *Chains) CompileShadowed(ctx context.Context, access entities.WorkspaceAccess, cellID int64, sql string) (string, []Shadowed, error) {
	cells, i, err := c.around(ctx, access, cellID, sql)
	if err != nil || cells == nil {
		return sql, nil, err
	}
	var out string
	var shadowed []Shadowed
	err = c.withChain(ctx, access, cells, func(ch *chain) error {
		var cerr error
		if _, shadowed, cerr = ch.links(i); cerr != nil && apperr.KindOf(cerr) != apperr.KindInvalid {
			return cerr
		}
		out, cerr = ch.compile(i)
		return cerr
	})
	return out, shadowed, err
}

// ShadowedProblems are shadowed (of a cell whose SQL is sql) as check warnings, placed in sql.
func ShadowedProblems(sql string, shadowed []Shadowed) []query.Problem {
	out := make([]query.Problem, len(shadowed))
	for k, s := range shadowed {
		out[k] = query.Warning(sql, s.Message, s.At, s.End)
	}
	return out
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
		links, _, err := ch.links(i)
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

// Dependencies are the cells each SQL cell of the notebook reads directly, by position, and the names
// a table and a cell both have. A cell DuckDB can't parse reads nothing.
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
			links, shadowed, err := ch.links(i)
			if e, ok := apperr.As(err); ok && e.Kind == apperr.KindInvalid {
				d.Error = e.Msg
			} else if err != nil {
				return err
			}
			for _, l := range links {
				d.Reads = append(d.Reads, CellRead{CellID: cells[l.cell].ID, Name: l.name})
			}
			d.Shadowed = shadowed
			if d.Conflicts, err = ch.conflicts(i); err != nil {
				return err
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
				defaulted, origin := query.WithDefaultsOrigin(sql)
				// Only parsed: json_serialize_sql never runs the SQL it's given.
				if err := ses.QueryRow(ctx, "SELECT CAST(json_serialize_sql("+duck.String(defaulted)+") AS VARCHAR)", nil, &tree); err != nil {
					return parsed{}, err
				}
				reads, ctes, ok, err := analysis.Reads(tree)
				for k, r := range reads {
					if r.At >= 0 {
						reads[k].At = origin(r.At)
					}
				}
				return parsed{reads: reads, ctes: ctes, ok: ok}, err
			},
			tables: func() (map[string]string, error) {
				rows, err := ses.Query(ctx, objectsSQL)
				if err != nil {
					return nil, err
				}
				defer func() { _ = rows.Close() }()
				out := map[string]string{}
				for rows.Next() {
					var n, kind string
					if err := rows.Scan(&n, &kind); err != nil {
						return nil, err
					}
					out[n] = kind
				}
				return out, rows.Err()
			},
		})
	})
}

// objectsSQL lists what a bare name in FROM reads in the workspace database, lowercased, with what it
// is. Not table macros (parameterized analyses): FROM m without m() doesn't read one.
const objectsSQL = `SELECT DISTINCT lower(table_name), CASE WHEN table_type = 'VIEW' THEN 'view' ELSE 'table' END
	FROM information_schema.tables WHERE table_catalog = current_database() AND table_schema = 'main'`

// parsed is what a cell's SQL reads by bare name (positions in the SQL as written), and its own CTE
// names. ok is false when it isn't one SELECT.
type parsed struct {
	reads []analysis.Read
	ctes  []string
	ok    bool
}

// chain resolves the names cells read to the cells above them.
type chain struct {
	cells []entities.Cell
	parse func(sql string) (parsed, error)
	// The workspace's tables and views, by lowercase name, with what each is.
	tables func() (map[string]string, error)

	memo    map[int]parsed
	objects map[string]string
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

// object is what the workspace object called name is (table or view), "" if there's none.
func (ch *chain) object(name string) (string, error) {
	if ch.objects == nil {
		t, err := ch.tables()
		if err != nil {
			return "", err
		}
		ch.objects = t
	}
	return ch.objects[name], nil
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

// links are the cells cell i reads directly, in the order its SQL names them, and the names it reads
// that are tables but also cells above (shadowed: it reads the tables). A table wins over cells of its
// name, so they never make it ambiguous or a forward read.
func (ch *chain) links(i int) ([]link, []Shadowed, error) {
	p, err := ch.parsedAt(i)
	if err != nil || !p.ok {
		return nil, nil, err
	}
	var out []link
	var shadowed []Shadowed
	for _, r := range p.reads {
		name := r.Name
		above, below := ch.named(name, 0, i), ch.named(name, i+1, len(ch.cells))
		if len(above) == 0 && len(below) == 0 {
			continue
		}
		kind, err := ch.object(name)
		if err != nil {
			return nil, nil, err
		}
		if kind != "" {
			if len(above) > 0 {
				shadowed = append(shadowed, ch.shadowed(i, r, kind, above))
			}
			continue
		}
		if len(above) > 1 {
			ids := make([]string, len(above))
			for k, j := range above {
				ids[k] = fmt.Sprint(ch.cells[j].ID)
			}
			return nil, shadowed, apperr.Invalid("%s reads '%s', but cells %s above it all have that name: rename all but one",
				capital(label(ch.cells[i])), name, strings.Join(ids, ", "))
		}
		if len(above) == 1 {
			out = append(out, link{name: name, cell: above[0]})
			continue
		}
		j := below[0]
		if ch.readsBack(j, i) {
			return nil, shadowed, apperr.Invalid("%s and %s read each other: a cell can only read cells above it",
				capital(label(ch.cells[i])), label(ch.cells[j]))
		}
		return nil, shadowed, apperr.Invalid("%s reads '%s', which is %s below it: a cell can only read cells above it (move it up)",
			capital(label(ch.cells[i])), name, label(ch.cells[j]))
	}
	return out, shadowed, nil
}

// shadowed is read r of cell i, a kind (table…) that the cells above (indexes) are named too.
func (ch *chain) shadowed(i int, r analysis.Read, kind string, above []int) Shadowed {
	s := Shadowed{Name: r.Name, Kind: kind, At: -1}
	labels := make([]string, len(above))
	for k, j := range above {
		s.Cells = append(s.Cells, ch.cells[j].ID)
		labels[k] = label(ch.cells[j])
	}
	verb := "has the same name and isn't read"
	if len(above) > 1 {
		verb = "have the same name and aren't read"
	}
	s.Message = fmt.Sprintf("'%s' is a %s: %s above %s (rename the cell to read it)",
		r.Name, kind, strings.Join(labels, " and "), verb)
	// The name as written there, bare or quoted; anything else (a position DuckDB got wrong) isn't marked.
	src, n := ch.cells[i].Content, len(r.Name)
	switch at := r.At; {
	case at < 0 || at+n > len(src):
	case strings.EqualFold(src[at:at+n], r.Name):
		s.At, s.End = at, at+n
	case src[at] == '"' && at+n+2 <= len(src) && strings.EqualFold(src[at+1:at+n+1], r.Name) && src[at+n+1] == '"':
		s.At, s.End = at, at+n+2
	}
	return s
}

// conflicts are the names cell i is read by that a table has too, and the cells below that read them.
func (ch *chain) conflicts(i int) ([]NameConflict, error) {
	var out []NameConflict
	for _, name := range referable(ch.cells[i]) {
		kind, err := ch.object(name)
		if err != nil || kind == "" {
			if err != nil {
				return nil, err
			}
			continue
		}
		c := NameConflict{Name: name, Kind: kind, ReadBy: []int64{}}
		for k := i + 1; k < len(ch.cells); k++ {
			if ch.cells[k].Kind != entities.CellSQL {
				continue
			}
			p, err := ch.parsedAt(k)
			if err != nil {
				return nil, err
			}
			if p.ok && slices.ContainsFunc(p.reads, func(r analysis.Read) bool { return r.Name == name }) {
				c.ReadBy = append(c.ReadBy, ch.cells[k].ID)
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// readsBack says whether cell j's SQL names cell i (a cycle when i reads j).
func (ch *chain) readsBack(j, i int) bool {
	p, err := ch.parsedAt(j)
	if err != nil || !p.ok {
		return false
	}
	for _, r := range p.reads {
		if slices.Contains(referable(ch.cells[i]), r.Name) {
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
		links, _, err := ch.links(k)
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
// ORDER BY the outermost. A WITH RECURSIVE statement is wrapped instead: in its clause every CTE sees
// every other, so a cell read could see the statement's own CTEs, or itself.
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
