-- A cell's key: a stable name a notebook kept as files (workbench notebooks push/pull) matches cells by.
-- Unique within a notebook; most cells made in the UI have none. Revisions keep it, so restoring a deleted
-- cell brings its key back.
ALTER TABLE cell ADD COLUMN key TEXT;
CREATE UNIQUE INDEX cell_key_idx ON cell (notebook_id, key) WHERE key IS NOT NULL;
ALTER TABLE cell_revision ADD COLUMN key TEXT;
