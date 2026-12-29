-- Notebook sources and licenses.
--
-- A notebook can say where its content came from, so a shared notebook can
-- meet the attribution terms of the openly licensed sources it is built from.
-- Each family's index.yml may declare a license for the family as a whole and
-- a list of sources; examples and fields refer to a source as "<id>" or
-- "<id>:<ref>". Content without a reference is the author's own writing.
--
--   content_indexes.license / license_url   the family's own license
--   content_sources        the sources a family declares, in index order
--   content_note_examples.source            an example's source reference
--   content_note_sources   a note's `sources:` map (field -> reference)
--   content_origin_sources an etymology origin's `sources:` map
--
-- Every column defaults to empty and the new tables start empty, so existing
-- notebooks are unchanged until they are pushed again with sources.
ALTER TABLE content_indexes
    ADD COLUMN license     TEXT NOT NULL DEFAULT '',
    ADD COLUMN license_url TEXT NOT NULL DEFAULT '';

CREATE TABLE content_sources (
    notebook_id VARCHAR(255) NOT NULL,
    family      VARCHAR(32)  NOT NULL,
    item_no     INT  NOT NULL,
    id          TEXT NOT NULL,
    name        TEXT NOT NULL,
    url         TEXT NOT NULL DEFAULT '',
    -- optional per-item link template; {ref} is replaced by a reference's ref
    link        TEXT NOT NULL DEFAULT '',
    license     TEXT NOT NULL DEFAULT '',
    license_url TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (notebook_id, family, item_no),
    FOREIGN KEY (notebook_id, family) REFERENCES content_indexes ON DELETE CASCADE
);

ALTER TABLE content_note_examples ADD COLUMN source TEXT NOT NULL DEFAULT '';

CREATE TABLE content_note_sources (
    notebook_id VARCHAR(255) NOT NULL,
    family      VARCHAR(32)  NOT NULL,
    file_no     INT  NOT NULL,
    entry_no    INT  NOT NULL,
    scene_no    INT  NOT NULL,
    note_no     INT  NOT NULL,
    -- meaning | definition | origin | note | pronunciation | synonyms | antonyms
    field       TEXT NOT NULL,
    source_ref  TEXT NOT NULL,
    PRIMARY KEY (notebook_id, family, file_no, entry_no, scene_no, note_no, field),
    FOREIGN KEY (notebook_id, family, file_no, entry_no, scene_no, note_no) REFERENCES content_notes ON DELETE CASCADE
);

CREATE TABLE content_origin_sources (
    notebook_id VARCHAR(255) NOT NULL,
    family      VARCHAR(32)  NOT NULL,
    file_no     INT  NOT NULL,
    entry_no    INT  NOT NULL,
    scene_no    INT  NOT NULL,
    origin_no   INT  NOT NULL,
    -- meaning | note
    field       TEXT NOT NULL,
    source_ref  TEXT NOT NULL,
    PRIMARY KEY (notebook_id, family, file_no, entry_no, scene_no, origin_no, field),
    FOREIGN KEY (notebook_id, family, file_no, entry_no, scene_no, origin_no) REFERENCES content_origins ON DELETE CASCADE
);
