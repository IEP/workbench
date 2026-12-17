-- An analysis's trust status: certified (reviewed, safe to build on) or deprecated (don't build on it;
-- status_note says what to use instead). Null for most. Only owners set it; changing a certified
-- analysis's SQL clears certification, as it no longer is what was reviewed.
ALTER TABLE analysis ADD COLUMN status TEXT CHECK (status IN ('certified', 'deprecated'));
ALTER TABLE analysis ADD COLUMN status_note TEXT;
ALTER TABLE analysis ADD COLUMN status_by INTEGER REFERENCES app_user(id) ON DELETE SET NULL;
ALTER TABLE analysis ADD COLUMN status_at DATETIME;
