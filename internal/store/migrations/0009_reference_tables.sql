-- Reference tables: small workspace tables edited cell by cell (mappings, overrides, targets), each row
-- carrying a stable key in its _row_id column. Keyed by table name, as DuckDB resolves it
-- (case-insensitive), since any plain table may be one, imported or not.
CREATE TABLE reference_table (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    table_name   TEXT NOT NULL COLLATE NOCASE,
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at   DATETIME NOT NULL,
    UNIQUE (workspace_id, table_name)
);

-- Each change made through the editor: a cell set, a row added or deleted, a column added. Values are
-- DuckDB's text rendering (NULL is NULL); a deleted or added row is kept whole, as a JSON object of
-- text values, so it can be put back.
CREATE TABLE reference_edit (
    id           INTEGER PRIMARY KEY,
    reference_id INTEGER NOT NULL REFERENCES reference_table(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    row_key      INTEGER,
    column_name  TEXT,
    old_value    TEXT,
    new_value    TEXT,
    row_values   TEXT,
    reverts      INTEGER REFERENCES reference_edit(id) ON DELETE SET NULL,
    edited_by    INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    edited_at    DATETIME NOT NULL
);
CREATE INDEX reference_edit_reference ON reference_edit (reference_id, id);
