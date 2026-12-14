-- Cubes: a semantic layer over the workspace's tables, defined in YAML (dimensions, measures, segments,
-- joins, pre-aggregations). The YAML is the source of truth; depends_on holds the workspace tables its SQL
-- reads (from the parse tree), for lineage and the rename/drop guards.
CREATE TABLE cube (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    yaml         TEXT NOT NULL,
    depends_on   TEXT NOT NULL DEFAULT '[]',
    -- Why the last background build of its pre-aggregations failed; null when it succeeded.
    build_error  TEXT,
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at   DATETIME NOT NULL,
    updated_at   DATETIME NOT NULL,
    UNIQUE (workspace_id, name)
);

-- A cube's pre-aggregations are table analyses it owns: refreshed and scheduled like any table analysis,
-- but changed only through the cube's YAML. The cube service drops their tables before deleting the cube;
-- the cascade only tidies up the rows.
ALTER TABLE analysis ADD COLUMN cube_id INTEGER REFERENCES cube(id) ON DELETE CASCADE;

-- Cube cells hold a cube query (JSON) in content. SQLite can't change a CHECK in place, so the table is
-- rebuilt (migrations run with foreign keys off; ids, and so revisions' cell_id, carry over).
CREATE TABLE cell_new (
    id          INTEGER PRIMARY KEY,
    notebook_id INTEGER NOT NULL REFERENCES notebook(id) ON DELETE CASCADE,
    position    INTEGER NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('sql', 'chart', 'markdown', 'ai', 'cube')),
    name        TEXT,
    content     TEXT NOT NULL DEFAULT '',
    config      TEXT NOT NULL DEFAULT '{}',
    analysis_id INTEGER REFERENCES analysis(id) ON DELETE SET NULL,
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);
INSERT INTO cell_new (id, notebook_id, position, kind, name, content, config, analysis_id, created_at, updated_at)
SELECT id, notebook_id, position, kind, name, content, config, analysis_id, created_at, updated_at FROM cell;
DROP TABLE cell;
ALTER TABLE cell_new RENAME TO cell;
CREATE INDEX cell_notebook_idx ON cell (notebook_id, position);
