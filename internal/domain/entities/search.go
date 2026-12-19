package entities

// SearchKind is what a search hit points at.
type SearchKind string

// The kinds of search hit.
const (
	SearchNotebook SearchKind = "notebook"
	SearchCell     SearchKind = "cell"
	SearchAnalysis SearchKind = "analysis"
	SearchCube     SearchKind = "cube"
	SearchMacro    SearchKind = "macro"
	SearchTable    SearchKind = "table"
	SearchColumn   SearchKind = "column"
	// An entity of the registry, found by its name, code, aliases or groups.
	SearchEntity SearchKind = "entity"
)

// SearchDoc is a document of the metadata search index that matched: a notebook title, a cell, an
// analysis, a cube or a macro note.
type SearchDoc struct {
	Kind SearchKind
	// The row's id; 0 for macro notes (keyed by Title).
	ID    int64
	Title string
	Body  string
	// Cells only: where the cell is.
	NotebookID    int64
	NotebookTitle string
	CellPosition  int64
	CellKind      CellKind
}

// SearchHit is one result of a workspace search.
type SearchHit struct {
	Kind SearchKind
	// The notebook, cell, analysis or cube id; 0 for macros, tables and columns (named by Title, Table
	// and Column).
	ID int64
	// The hit's name: notebook title, cell name, analysis, cube, macro or table name, or table.column.
	Title string
	// The matching line, trimmed to around the match; "" when only the title matched.
	Snippet string
	// 1-based line of the snippet in the hit's text (SQL, markdown, YAML or note); 0 with no snippet.
	Line int
	// Cells: their notebook and position; CellKind is sql, markdown, chart, ai or cube.
	NotebookID    int64
	NotebookTitle string
	CellPosition  int64
	CellKind      CellKind
	// Tables and columns.
	Table  string
	Column string
}
