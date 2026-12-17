-- Notes on workspace macros (CREATE MACRO): what a shared function computes and how to call it. Kept
-- apart from table_note: a macro may share its name with a table, and a table's notes go when the
-- table is dropped or its name is taken. A note stays when its macro is replaced (CREATE OR REPLACE)
-- and goes when it is dropped: DuckDB tells nobody, so the server checks the noted names after each
-- write to the workspace's database (MacroLibrary.PruneNotes). Names compare case-insensitively, as
-- DuckDB resolves them.
CREATE TABLE macro_note (
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    macro_name   TEXT NOT NULL COLLATE NOCASE,
    description  TEXT NOT NULL,
    updated_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    updated_at   DATETIME NOT NULL,
    PRIMARY KEY (workspace_id, macro_name)
);
