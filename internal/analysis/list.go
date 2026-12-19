package analysis

import (
	"context"
	"fmt"
	"strings"

	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

// columnsSQL lists the columns of every table and view of the workspace's own schema. Table macros
// have none: their columns only exist per call (Describe has them).
const columnsSQL = `
SELECT table_name, column_name, data_type FROM duckdb_columns()
WHERE database_name = current_database() AND schema_name = 'main' AND NOT internal
ORDER BY table_name, column_index`

// List is every workspace table, view and parameterized analysis with its kind, size and columns, by
// name: what table lists show. Origin, SQL and dependencies are Describe's.
func (c *Catalog) List(ctx context.Context, access entities.WorkspaceAccess) ([]Table, error) {
	kinds, err := c.Kinds(ctx, access)
	if err != nil {
		return nil, err
	}
	var objs []object
	cols := map[string][]Column{}
	err = c.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		if objs, err = listObjects(ctx, ses); err != nil {
			return err
		}
		rows, err := ses.Query(ctx, columnsSQL)
		if err != nil {
			return fmt.Errorf("list columns: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var table string
			var col Column
			if err := rows.Scan(&table, &col.Name, &col.Type); err != nil {
				return fmt.Errorf("list columns: %w", err)
			}
			cols[table] = append(cols[table], col)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	owners, err := c.rollupOwners(ctx, access)
	if err != nil {
		return nil, err
	}
	allNotes, err := c.notes.List(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	notes := map[string][]entities.TableNote{}
	for _, n := range allNotes {
		notes[strings.ToLower(n.Table)] = append(notes[strings.ToLower(n.Table)], n)
	}
	out := make([]Table, 0, len(objs))
	for _, o := range objs {
		// A macro may share a table's or view's name (objects come sorted by name): the table or view
		// is what the name reads, so it's the one listed.
		if n := len(out); n > 0 && strings.EqualFold(out[n-1].Name, o.Name) {
			if o.Engine == EngineMacro {
				continue
			}
			out = out[:n-1]
		}
		k, ok := kinds[o.Name]
		if !ok {
			k = KindOf(o.Engine, false, false)
		}
		c := cols[o.Name]
		if c == nil {
			c = []Column{}
		}
		t := Table{
			Name: o.Name, Kind: k, Engine: o.Engine, Rows: o.Rows, Columns: c, Cube: owners[strings.ToLower(o.Name)], System: o.System,
			DependsOn: []string{}, UsedBy: []string{},
		}
		annotate(&t, notes[strings.ToLower(o.Name)])
		out = append(out, t)
	}
	return out, nil
}
