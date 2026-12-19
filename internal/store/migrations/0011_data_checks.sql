-- Data checks: assertions on a workspace table (not null, unique, accepted values, row count, freshness,
-- or SQL returning the failing rows), run after each refresh and on demand. Keyed by table name, as
-- DuckDB resolves it (case-insensitive); the latest result is kept on the check, earlier ones in
-- data_check_run.
CREATE TABLE data_check (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    table_name   TEXT NOT NULL COLLATE NOCASE,
    kind         TEXT NOT NULL,
    -- The kind's parameters, as JSON (columns, accepted values, bounds, SQL).
    params       TEXT NOT NULL,
    -- error holds back what reads the table while it fails; warn only reports.
    severity     TEXT NOT NULL,
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at   DATETIME NOT NULL,
    updated_at   DATETIME NOT NULL,
    -- The latest result: pass, fail or error; null until the check first runs.
    status       TEXT,
    ran_at       DATETIME,
    failing_rows INTEGER,
    observed     TEXT,
    sample       TEXT,
    error        TEXT,
    duration_ms  INTEGER
);
CREATE INDEX data_check_table ON data_check (workspace_id, table_name);

CREATE TABLE data_check_run (
    id           INTEGER PRIMARY KEY,
    check_id     INTEGER NOT NULL REFERENCES data_check(id) ON DELETE CASCADE,
    status       TEXT NOT NULL,
    ran_at       DATETIME NOT NULL,
    failing_rows INTEGER,
    observed     TEXT,
    -- Up to a few failing rows, as a JSON array of JSON objects.
    sample       TEXT,
    error        TEXT,
    duration_ms  INTEGER NOT NULL,
    -- What started it: refresh, schedule or manual.
    trigger      TEXT NOT NULL
);
CREATE INDEX data_check_run_check ON data_check_run (check_id, id);

-- Where a workspace's check alerts go: one webhook, set by an owner. The secret signs each delivery
-- (HMAC-SHA256), sealed under the server's secret key. The last delivery's outcome is kept for the
-- settings page.
CREATE TABLE check_webhook (
    workspace_id       INTEGER PRIMARY KEY REFERENCES workspace(id) ON DELETE CASCADE,
    url                TEXT NOT NULL,
    secret             TEXT,
    updated_by         INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    updated_at         DATETIME NOT NULL,
    delivered_at       DATETIME,
    delivery_status    INTEGER,
    delivery_error     TEXT
);
