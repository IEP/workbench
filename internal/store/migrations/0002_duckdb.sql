-- The data moved from ClickHouse to embedded DuckDB: one database file per workspace, under
-- <data_dir>/workspaces/<id>. Nothing was carried over, so what described ClickHouse objects goes:
-- imported tables, analyses, import drafts and connections (whose secrets lived in ClickHouse named
-- collections). Workspaces, members, notebooks and everything else stay.
-- Migrations run with foreign keys off, so ON DELETE actions don't fire: do cell.analysis_id's SET NULL by hand.
UPDATE cell SET analysis_id = NULL WHERE analysis_id IS NOT NULL;
DELETE FROM import_draft;
DELETE FROM analysis;
DELETE FROM data_source;
DELETE FROM connection;

-- workspace.ch_database named the ClickHouse database. SQLite can't drop a UNIQUE column in place, so
-- the table is rebuilt (migrations run with foreign keys off). The AUTOINCREMENT counter carries over:
-- a deleted workspace's id is still never given out again.
CREATE TABLE workspace_new (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    slug        TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    created_at  DATETIME NOT NULL
);
INSERT INTO workspace_new (id, slug, name, created_at) SELECT id, slug, name, created_at FROM workspace;
-- sqlite_sequence has no key on name: make sure the row exists, then raise it to the old counter.
INSERT INTO sqlite_sequence (name, seq)
SELECT 'workspace_new', 0 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'workspace_new');
UPDATE sqlite_sequence
SET seq = (SELECT max(seq) FROM sqlite_sequence WHERE name IN ('workspace', 'workspace_new'))
WHERE name = 'workspace_new';
DROP TABLE workspace;
ALTER TABLE workspace_new RENAME TO workspace;

-- External connections. Secrets (passwords, S3 secret keys) are stored encrypted under the server's
-- secret key, bound to the workspace and connection; they are only ever decrypted into the short-lived
-- DuckDB instance that reads a remote source.
DROP TABLE connection;
CREATE TABLE connection (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('postgresql', 'mysql', 's3')),
    params       TEXT NOT NULL DEFAULT '{}',
    secret       TEXT NOT NULL,
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at   DATETIME NOT NULL,
    UNIQUE (workspace_id, name)
);

-- Live remote views are gone: workspace SQL can't reach the network. Every import is a snapshot, and
-- data_source.definition now holds what a refresh re-reads (the source spec and column plan, as JSON).
ALTER TABLE data_source DROP COLUMN live;
