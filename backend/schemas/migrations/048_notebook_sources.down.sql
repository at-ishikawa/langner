-- Reverse 048_notebook_sources.
DROP TABLE IF EXISTS content_origin_sources;
DROP TABLE IF EXISTS content_note_sources;
ALTER TABLE content_note_examples DROP COLUMN IF EXISTS source;
DROP TABLE IF EXISTS content_sources;
ALTER TABLE content_indexes
    DROP COLUMN IF EXISTS license_url,
    DROP COLUMN IF EXISTS license;
