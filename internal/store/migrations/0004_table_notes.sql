-- Notes on workspace tables and their columns: caveats, units, how a column may be summed. Any table
-- has them, whatever made it (an import, an analysis or raw SQL), so they're keyed by name rather than
-- hung on data_source or analysis. column_name '' is the table's own note. Names compare
-- case-insensitively, as DuckDB resolves them.
CREATE TABLE table_note (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    table_name   TEXT NOT NULL COLLATE NOCASE,
    column_name  TEXT NOT NULL DEFAULT '' COLLATE NOCASE,
    description  TEXT NOT NULL,
    updated_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    updated_at   DATETIME NOT NULL,
    UNIQUE (workspace_id, table_name, column_name)
);
