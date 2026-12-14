-- Metadata schema. Timestamps are written by the server in UTC with millisecond precision; JSON columns
-- are TEXT holding JSON.

CREATE TABLE app_user (
    id            INTEGER PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL,
    password_hash TEXT,
    oidc_subject  TEXT UNIQUE,
    is_admin      BOOLEAN NOT NULL DEFAULT FALSE,
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,   -- can't sign in; sessions and tokens stop working
    created_at    DATETIME NOT NULL
);

-- AUTOINCREMENT: a workspace id is never reused, not even after a rolled-back creation or a deletion. Its
-- ClickHouse objects are named after it (ws_<id>, ws_<id>_editor, ws<id>_<connection>), so a reused id could
-- adopt, or a late cleanup could destroy, another workspace's database and logins.
CREATE TABLE workspace (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    slug        TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    ch_database TEXT NOT NULL UNIQUE,                -- the ClickHouse database holding its tables
    created_at  DATETIME NOT NULL
);

CREATE TABLE membership (
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    user_id      INTEGER NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
    role         TEXT NOT NULL CHECK (role IN ('owner', 'editor', 'viewer')),
    PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX membership_user_idx ON membership (user_id);

-- Login sessions: the cookie carries a random token; only its SHA-256 is stored.
CREATE TABLE user_session (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE,
    created_at   DATETIME NOT NULL,
    expires_at   DATETIME NOT NULL,
    last_seen_at DATETIME NOT NULL,
    user_agent   TEXT
);
CREATE INDEX user_session_user_idx ON user_session (user_id);

-- Personal access tokens: wbk_<id>_<secret>; only SHA-256(secret) is stored.
CREATE TABLE api_token (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    secret_hash  TEXT NOT NULL,
    scope        TEXT NOT NULL CHECK (scope IN ('read', 'write', 'admin')),
    workspace_id INTEGER REFERENCES workspace(id) ON DELETE CASCADE,   -- NULL: every workspace of the user
    created_at   DATETIME NOT NULL,
    expires_at   DATETIME,
    last_used_at DATETIME,
    revoked_at   DATETIME
);
CREATE INDEX api_token_user_idx ON api_token (user_id);

-- External connections. Secrets (passwords, S3 secret keys) are NOT stored here: they live only in the
-- ClickHouse named collection the connection points to.
CREATE TABLE connection (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('postgresql', 'mysql', 's3')),
    collection   TEXT NOT NULL UNIQUE,
    params       TEXT NOT NULL DEFAULT '{}',
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at   DATETIME NOT NULL,
    UNIQUE (workspace_id, name)
);

-- Imported tables. A snapshot keeps its `definition` (the SELECT over the table function) for refreshes.
CREATE TABLE data_source (
    id                    INTEGER PRIMARY KEY,
    workspace_id          INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    table_name            TEXT NOT NULL,
    kind                  TEXT NOT NULL,          -- upload | paste | url | s3 | postgresql | mysql
    origin                TEXT,                   -- file name, URL, collection, ...
    format                TEXT,
    live                  BOOLEAN NOT NULL DEFAULT FALSE,
    row_count             INTEGER,
    definition            TEXT,
    connection_id         INTEGER REFERENCES connection(id) ON DELETE RESTRICT,
    created_by            INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at            DATETIME NOT NULL,
    refreshed_at          DATETIME,
    -- Scheduled refresh. The last attempt (successful or not) sets the next one, so a failing source
    -- retries at its own pace. Each run re-checks that refresh_scheduled_by is still an editor.
    refresh_every_minutes INTEGER CHECK (refresh_every_minutes BETWEEN 5 AND 10080),
    refresh_attempt_at    DATETIME,
    refresh_error         TEXT,
    refresh_scheduled_by  INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    UNIQUE (workspace_id, table_name)
);

-- An import in progress: a staged file or a remote source, plus the options shaped in the preview.
-- Committed drafts are deleted; abandoned ones expire.
CREATE TABLE import_draft (
    id           TEXT PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    file_name    TEXT NOT NULL,
    format       TEXT NOT NULL,
    staged_path  TEXT,
    size_bytes   INTEGER NOT NULL,
    options      TEXT NOT NULL DEFAULT '{}',
    source       TEXT,                           -- remote drafts: the source spec (JSON)
    created_at   DATETIME NOT NULL,
    expires_at   DATETIME NOT NULL
);
CREATE INDEX import_draft_expiry_idx ON import_draft (expires_at);

-- Named analyses: SQL saved as a view (always fresh) or a table (refreshed on demand) in the workspace database.
CREATE TABLE analysis (
    id                    INTEGER PRIMARY KEY,
    workspace_id          INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    name                  TEXT NOT NULL,
    sql                   TEXT NOT NULL,
    materialization       TEXT NOT NULL CHECK (materialization IN ('view', 'table')),
    depends_on            TEXT NOT NULL DEFAULT '[]',   -- workspace table names, from EXPLAIN QUERY TREE
    external              TEXT NOT NULL DEFAULT '[]',   -- table functions read directly (url, s3, postgresql…)
    created_by            INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at            DATETIME NOT NULL,
    updated_at            DATETIME NOT NULL,
    refreshed_at          DATETIME,
    refresh_every_minutes INTEGER CHECK (refresh_every_minutes BETWEEN 5 AND 10080),
    refresh_attempt_at    DATETIME,
    refresh_error         TEXT,
    refresh_scheduled_by  INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    UNIQUE (workspace_id, name)
);

-- Folders group a workspace's notebooks and nest inside each other (parent_id null: top level). Names are
-- unique among siblings, regardless of case. Deleting a folder moves its notebooks and subfolders up to
-- its parent (done by the server before the delete, so parent_id has no cascade).
CREATE TABLE folder (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    parent_id    INTEGER REFERENCES folder(id),
    name         TEXT NOT NULL,
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at   DATETIME NOT NULL,
    updated_at   DATETIME NOT NULL
);
CREATE UNIQUE INDEX folder_sibling_name_idx ON folder (workspace_id, coalesce(parent_id, 0), name COLLATE NOCASE);
CREATE INDEX folder_parent_idx ON folder (parent_id);

CREATE TABLE notebook (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    folder_id    INTEGER REFERENCES folder(id) ON DELETE SET NULL,
    title        TEXT NOT NULL,
    params       TEXT NOT NULL DEFAULT '{}',     -- values for {name:Type} placeholders, by name
    created_by   INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at   DATETIME NOT NULL,
    updated_at   DATETIME NOT NULL
);
CREATE INDEX notebook_workspace_idx ON notebook (workspace_id);
CREATE INDEX notebook_folder_idx ON notebook (folder_id);

CREATE TABLE cell (
    id          INTEGER PRIMARY KEY,
    notebook_id INTEGER NOT NULL REFERENCES notebook(id) ON DELETE CASCADE,
    position    INTEGER NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('sql', 'chart', 'markdown', 'ai')),
    name        TEXT,
    content     TEXT NOT NULL DEFAULT '',
    config      TEXT NOT NULL DEFAULT '{}',
    -- A cell can publish its SQL as an analysis; the analysis keeps its own copy, so autosave never
    -- changes the live view.
    analysis_id INTEGER REFERENCES analysis(id) ON DELETE SET NULL,
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);
CREATE INDEX cell_notebook_idx ON cell (notebook_id, position);

-- A cell's previous state, saved before each change or delete, so edits can be undone. No foreign key to
-- cell: revisions of a deleted cell stay, so the cell can be brought back. `via`: 'ui' (autosave bursts
-- are coalesced) or 'cli' (each change is kept, so an agent's edit between two of a person's never hides
-- the state in between).
CREATE TABLE cell_revision (
    id          INTEGER PRIMARY KEY,
    notebook_id INTEGER NOT NULL REFERENCES notebook(id) ON DELETE CASCADE,
    cell_id     INTEGER NOT NULL,
    action      TEXT NOT NULL CHECK (action IN ('edit', 'delete', 'restore')),
    kind        TEXT NOT NULL,
    position    INTEGER NOT NULL,
    name        TEXT,
    content     TEXT NOT NULL,
    config      TEXT NOT NULL DEFAULT '{}',
    via         TEXT NOT NULL DEFAULT 'ui' CHECK (via IN ('ui', 'cli')),
    created_by  INTEGER REFERENCES app_user(id) ON DELETE SET NULL,
    created_at  DATETIME NOT NULL
);
CREATE INDEX cell_revision_notebook_idx ON cell_revision (notebook_id, created_at DESC);

-- Bring-your-own-key LLM providers, per user. The key is AES-256-GCM encrypted under the server's secret key.
CREATE TABLE provider_key (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
    provider    TEXT NOT NULL CHECK (provider IN ('anthropic', 'openai', 'openai_compatible', 'gemini')),
    label       TEXT NOT NULL,
    model       TEXT NOT NULL,
    base_url    TEXT,
    key_enc     TEXT NOT NULL,
    key_last4   TEXT NOT NULL,
    created_at  DATETIME NOT NULL
);
CREATE INDEX provider_key_user_idx ON provider_key (user_id);

-- Assistant conversations, one per notebook and user (or free-standing). `transcript` is what the UI shows;
-- `native` is the provider's own message list, replayed unchanged while the same provider/model continues.
CREATE TABLE ai_thread (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    notebook_id  INTEGER REFERENCES notebook(id) ON DELETE CASCADE,
    user_id      INTEGER NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
    transcript   TEXT NOT NULL DEFAULT '[]',
    native       TEXT,
    native_for   TEXT,
    created_at   DATETIME NOT NULL,
    updated_at   DATETIME NOT NULL
);
CREATE INDEX ai_thread_lookup_idx ON ai_thread (workspace_id, notebook_id, user_id);
