-- Assistant threads by mode: 'notebook' (every read-only tool, cells proposed) or 'cubes' (questions answered only
-- from cubes, as viewers ask them in a report). A person's threads in the two modes never share history.
ALTER TABLE ai_thread ADD COLUMN mode TEXT NOT NULL DEFAULT 'notebook';
DROP INDEX ai_thread_lookup_idx;
CREATE INDEX ai_thread_lookup_idx ON ai_thread (workspace_id, notebook_id, user_id, mode);
