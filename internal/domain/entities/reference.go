package entities

import (
	"time"

	"github.com/guregu/null/v6"
)

// ReferenceTable marks a workspace table as edited cell by cell: a mapping, overrides, targets, an alias
// list. Its rows carry a stable key (RowKeyColumn).
type ReferenceTable struct {
	ID          int64
	WorkspaceID int64
	Table       string
	CreatedBy   null.Int
	CreatedAt   time.Time
}

// RowKeyColumn is the BIGINT column of a reference table that identifies its rows for edits. It is an
// ordinary column: SQL sees it (SELECT * EXCLUDE (_row_id) leaves it out).
const RowKeyColumn = "_row_id"

// ReferenceEditKind is what an edit of a reference table did.
type ReferenceEditKind string

// The kinds of reference table edit.
const (
	EditSet       ReferenceEditKind = "set"
	EditInsert    ReferenceEditKind = "insert"
	EditDelete    ReferenceEditKind = "delete"
	EditAddColumn ReferenceEditKind = "add_column"
)

// ReferenceEdit is one change made through the editor. Values are DuckDB's text rendering; null is NULL.
type ReferenceEdit struct {
	ID          int64
	ReferenceID int64
	Kind        ReferenceEditKind
	// Set, insert and delete.
	RowKey null.Int
	// Set and add_column (add_column: New is the column's type).
	Column null.String
	Old    null.String
	New    null.String
	// Insert and delete: the whole row, column → value.
	Row map[string]null.String
	// The edit this one reverted.
	Reverts  null.Int
	EditedBy null.Int
	EditedAt time.Time
}
