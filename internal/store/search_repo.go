package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
)

// SearchIndex implements domain.SearchIndex on the search_doc FTS5 table (migration 0008), which
// triggers keep in step with the tables it indexes.
type SearchIndex struct{ db *DB }

var _ domain.SearchIndex = (*SearchIndex)(nil)

// NewSearchIndex returns the index on db.
func NewSearchIndex(db *DB) *SearchIndex { return &SearchIndex{db: db} }

// searchSQL is written by hand: sqlc doesn't know FTS5's hidden table column, which MATCH and bm25
// take. A title match weighs ten times a body match. A document's rowid is its row's id * 8 + a kind
// code, so rowid / 8 is the id.
const searchSQL = `
SELECT s.rowid / 8, s.kind, s.title, s.body, c.notebook_id, c.position, c.kind, n.title
FROM search_doc s
LEFT JOIN cell c ON s.kind = 'cell' AND c.id = s.rowid / 8
LEFT JOIN notebook n ON n.id = c.notebook_id
WHERE search_doc MATCH ? AND s.workspace_id = ?
ORDER BY bm25(search_doc, 10.0, 1.0)
LIMIT ?`

func (r *SearchIndex) Search(ctx context.Context, workspaceID int64, phrases []string, limit int) ([]entities.SearchDoc, error) {
	if len(phrases) == 0 {
		return []entities.SearchDoc{}, nil
	}
	rows, err := r.db.conn(ctx).QueryContext(ctx, searchSQL, matchExpr(phrases), workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []entities.SearchDoc{}
	for rows.Next() {
		var d entities.SearchDoc
		var notebookID, position sql.NullInt64
		var cellKind, notebookTitle sql.NullString
		if err := rows.Scan(&d.ID, &d.Kind, &d.Title, &d.Body, &notebookID, &position, &cellKind, &notebookTitle); err != nil {
			return nil, fmt.Errorf("search: %w", err)
		}
		if d.Kind == entities.SearchMacro {
			d.ID = 0
		}
		d.NotebookID, d.CellPosition = notebookID.Int64, position.Int64
		d.CellKind, d.NotebookTitle = entities.CellKind(cellKind.String), notebookTitle.String
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	return out, nil
}

// matchExpr is an FTS5 query requiring every phrase. Each is quoted, so it is matched literally (with the
// trigram tokenizer: as a substring) whatever operators or punctuation it holds.
func matchExpr(phrases []string) string {
	quoted := make([]string, len(phrases))
	for i, p := range phrases {
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(quoted, " AND ")
}
