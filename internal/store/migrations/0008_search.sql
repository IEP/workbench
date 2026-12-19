-- Workspace search: one FTS5 index over the text kept here (notebook titles, cells, analyses, cubes and
-- macro notes), kept in step by triggers so no write path can forget it. The trigram tokenizer makes every
-- phrase a case-insensitive substring match, so a sheet name quoted inside SQL ('CO2 from Energy') or part
-- of an identifier is found, not only whole words. Table and column names and their notes are matched
-- against the live DuckDB catalog at query time instead: a note on a table dropped with raw SQL is stale.
--
-- A document's rowid is its row's id * 8 + a code per kind (1 notebook, 2 cell, 3 analysis, 4 cube,
-- 5 macro note), so the triggers replace and delete by rowid, without scanning the index. A migration
-- that rebuilds one of these tables drops its triggers with it and must create them again. macro_note has
-- no INTEGER PRIMARY KEY, so its implicit rowid is used: stable, as the server never runs VACUUM.
CREATE VIRTUAL TABLE search_doc USING fts5(
    title,
    body,
    workspace_id UNINDEXED,
    kind UNINDEXED,
    tokenize = 'trigram'
);

CREATE TRIGGER search_notebook_insert AFTER INSERT ON notebook BEGIN
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind) VALUES (new.id * 8 + 1, new.title, '', new.workspace_id, 'notebook');
END;
CREATE TRIGGER search_notebook_update AFTER UPDATE OF title ON notebook BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 1;
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind) VALUES (new.id * 8 + 1, new.title, '', new.workspace_id, 'notebook');
END;
CREATE TRIGGER search_notebook_delete AFTER DELETE ON notebook BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 1;
END;

CREATE TRIGGER search_cell_insert AFTER INSERT ON cell BEGIN
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
    SELECT new.id * 8 + 2, coalesce(new.name, ''), new.content, workspace_id, 'cell' FROM notebook WHERE id = new.notebook_id;
END;
CREATE TRIGGER search_cell_update AFTER UPDATE OF name, content ON cell BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 2;
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
    SELECT new.id * 8 + 2, coalesce(new.name, ''), new.content, workspace_id, 'cell' FROM notebook WHERE id = new.notebook_id;
END;
CREATE TRIGGER search_cell_delete AFTER DELETE ON cell BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 2;
END;

CREATE TRIGGER search_analysis_insert AFTER INSERT ON analysis BEGIN
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
    VALUES (new.id * 8 + 3, new.name, new.sql || char(10) || coalesce(new.status_note, ''), new.workspace_id, 'analysis');
END;
CREATE TRIGGER search_analysis_update AFTER UPDATE OF name, sql, status_note ON analysis BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 3;
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
    VALUES (new.id * 8 + 3, new.name, new.sql || char(10) || coalesce(new.status_note, ''), new.workspace_id, 'analysis');
END;
CREATE TRIGGER search_analysis_delete AFTER DELETE ON analysis BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 3;
END;

CREATE TRIGGER search_cube_insert AFTER INSERT ON cube BEGIN
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind) VALUES (new.id * 8 + 4, new.name, new.yaml, new.workspace_id, 'cube');
END;
CREATE TRIGGER search_cube_update AFTER UPDATE OF name, yaml ON cube BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 4;
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind) VALUES (new.id * 8 + 4, new.name, new.yaml, new.workspace_id, 'cube');
END;
CREATE TRIGGER search_cube_delete AFTER DELETE ON cube BEGIN
    DELETE FROM search_doc WHERE rowid = old.id * 8 + 4;
END;

CREATE TRIGGER search_macro_note_insert AFTER INSERT ON macro_note BEGIN
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
    VALUES (new.rowid * 8 + 5, new.macro_name, new.description, new.workspace_id, 'macro');
END;
CREATE TRIGGER search_macro_note_update AFTER UPDATE ON macro_note BEGIN
    DELETE FROM search_doc WHERE rowid = old.rowid * 8 + 5;
    INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
    VALUES (new.rowid * 8 + 5, new.macro_name, new.description, new.workspace_id, 'macro');
END;
CREATE TRIGGER search_macro_note_delete AFTER DELETE ON macro_note BEGIN
    DELETE FROM search_doc WHERE rowid = old.rowid * 8 + 5;
END;

-- What exists already.
INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
SELECT id * 8 + 1, title, '', workspace_id, 'notebook' FROM notebook;
INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
SELECT c.id * 8 + 2, coalesce(c.name, ''), c.content, n.workspace_id, 'cell' FROM cell c JOIN notebook n ON n.id = c.notebook_id;
INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
SELECT id * 8 + 3, name, sql || char(10) || coalesce(status_note, ''), workspace_id, 'analysis' FROM analysis;
INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
SELECT id * 8 + 4, name, yaml, workspace_id, 'cube' FROM cube;
INSERT INTO search_doc (rowid, title, body, workspace_id, kind)
SELECT rowid * 8 + 5, macro_name, description, workspace_id, 'macro' FROM macro_note;
