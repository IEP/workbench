-- The entity registry: a workspace's countries, regions and aggregates by code, the names sources call
-- them (aliases), and groups of them with year-bounded memberships (EU-27 without GBR from 2020). Panels
-- with entities: registry resolve names through it at query time, from read-only copies the server keeps
-- in the workspace database (registry_entities, registry_aliases, registry_group_members).
CREATE TABLE entity (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    code         TEXT NOT NULL,
    name         TEXT NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('country', 'region', 'aggregate')),
    UNIQUE (workspace_id, code)
);

-- alias_key is the alias as matched: trimmed and lower-cased. source NULL: the alias holds for any
-- source; else only for the cube or table of that name (lower-cased).
CREATE TABLE entity_alias (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL,
    code         TEXT NOT NULL,
    alias        TEXT NOT NULL,
    alias_key    TEXT NOT NULL,
    source       TEXT,
    FOREIGN KEY (workspace_id, code) REFERENCES entity (workspace_id, code) ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE UNIQUE INDEX entity_alias_key ON entity_alias (workspace_id, alias_key, ifnull(source, ''));
CREATE INDEX entity_alias_code ON entity_alias (workspace_id, code);

CREATE TABLE entity_group (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    title        TEXT NOT NULL,
    UNIQUE (workspace_id, name)
);

-- from_year and to_year are inclusive; NULL is open-ended. A code's spans in one group don't overlap
-- (the service checks), so a group never counts a member twice in a year.
CREATE TABLE group_member (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL,
    group_name   TEXT NOT NULL,
    code         TEXT NOT NULL,
    from_year    INTEGER,
    to_year      INTEGER,
    FOREIGN KEY (workspace_id, group_name) REFERENCES entity_group (workspace_id, name) ON DELETE CASCADE ON UPDATE CASCADE,
    FOREIGN KEY (workspace_id, code) REFERENCES entity (workspace_id, code) ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX group_member_group ON group_member (workspace_id, group_name, code);
CREATE INDEX group_member_code ON group_member (workspace_id, code);

-- Bumped by every change to the registry (by triggers, so no write path forgets it): the workspace
-- database's copies are rebuilt when theirs differs.
CREATE TABLE entity_registry_revision (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspace(id) ON DELETE CASCADE,
    revision     INTEGER NOT NULL
);

CREATE TRIGGER entity_revision_insert AFTER INSERT ON entity BEGIN
    INSERT INTO entity_registry_revision (workspace_id, revision) VALUES (new.workspace_id, 1)
    ON CONFLICT (workspace_id) DO UPDATE SET revision = revision + 1;
END;
CREATE TRIGGER entity_revision_update AFTER UPDATE ON entity BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = new.workspace_id;
END;
CREATE TRIGGER entity_revision_delete AFTER DELETE ON entity BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = old.workspace_id;
END;
CREATE TRIGGER entity_alias_revision_insert AFTER INSERT ON entity_alias BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = new.workspace_id;
END;
CREATE TRIGGER entity_alias_revision_update AFTER UPDATE ON entity_alias BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = new.workspace_id;
END;
CREATE TRIGGER entity_alias_revision_delete AFTER DELETE ON entity_alias BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = old.workspace_id;
END;
CREATE TRIGGER entity_group_revision_insert AFTER INSERT ON entity_group BEGIN
    INSERT INTO entity_registry_revision (workspace_id, revision) VALUES (new.workspace_id, 1)
    ON CONFLICT (workspace_id) DO UPDATE SET revision = revision + 1;
END;
CREATE TRIGGER entity_group_revision_update AFTER UPDATE ON entity_group BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = new.workspace_id;
END;
CREATE TRIGGER entity_group_revision_delete AFTER DELETE ON entity_group BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = old.workspace_id;
END;
CREATE TRIGGER group_member_revision_insert AFTER INSERT ON group_member BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = new.workspace_id;
END;
CREATE TRIGGER group_member_revision_update AFTER UPDATE ON group_member BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = new.workspace_id;
END;
CREATE TRIGGER group_member_revision_delete AFTER DELETE ON group_member BEGIN
    UPDATE entity_registry_revision SET revision = revision + 1 WHERE workspace_id = old.workspace_id;
END;

-- Search: one document per entity (rowid id * 8 + 6, see 0008_search.sql): its name, with its code,
-- aliases and the titles of its groups as the body. Kept in step by the triggers below.
CREATE TRIGGER search_entity_insert AFTER INSERT ON entity BEGIN
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind) VALUES (new.id * 8 + 6, new.name, new.code, new.workspace_id, 'entity');
END;
CREATE TRIGGER search_entity_update AFTER UPDATE OF code, name ON entity BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 6;
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
    SELECT e.id * 8 + 6, e.name, e.code
        || coalesce((SELECT char(10) || group_concat(a.alias, char(10)) FROM entity_alias a WHERE a.workspace_id = e.workspace_id AND a.code = e.code), '')
        || coalesce((SELECT char(10) || group_concat(g.title, char(10)) FROM group_member m JOIN entity_group g ON g.workspace_id = m.workspace_id AND g.name = m.group_name
                     WHERE m.workspace_id = e.workspace_id AND m.code = e.code), ''),
        e.workspace_id, 'entity'
    FROM entity e WHERE e.id = new.id;
END;
CREATE TRIGGER search_entity_delete AFTER DELETE ON entity BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 6;
END;
-- A change to an alias, a membership or a group's title rewrites the entity's document by touching its
-- name (an UPDATE to the same value still fires search_entity_update).
CREATE TRIGGER search_entity_alias_insert AFTER INSERT ON entity_alias BEGIN
    UPDATE entity SET name = name WHERE workspace_id = new.workspace_id AND code = new.code;
END;
CREATE TRIGGER search_entity_alias_delete AFTER DELETE ON entity_alias BEGIN
    UPDATE entity SET name = name WHERE workspace_id = old.workspace_id AND code = old.code;
END;
CREATE TRIGGER search_group_member_insert AFTER INSERT ON group_member BEGIN
    UPDATE entity SET name = name WHERE workspace_id = new.workspace_id AND code = new.code;
END;
CREATE TRIGGER search_group_member_delete AFTER DELETE ON group_member BEGIN
    UPDATE entity SET name = name WHERE workspace_id = old.workspace_id AND code = old.code;
END;
CREATE TRIGGER search_entity_group_update AFTER UPDATE OF title ON entity_group BEGIN
    UPDATE entity SET name = name WHERE workspace_id = new.workspace_id
        AND code IN (SELECT code FROM group_member WHERE workspace_id = new.workspace_id AND group_name = new.name);
END;
