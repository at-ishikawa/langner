-- Root Family quiz (sort words by root, name the root).
--
-- content_origin_look_alikes: an etymology origin's optional `look_alikes`
-- list — English words that look like they contain the origin but are
-- unrelated, used as decoys. A child of content_origins like
-- content_origin_forms, so replacing a notebook's content replaces them too.
CREATE TABLE content_origin_look_alikes (
    notebook_id VARCHAR(255) NOT NULL,
    family      VARCHAR(32)  NOT NULL,
    file_no     INT  NOT NULL,
    entry_no    INT  NOT NULL,
    scene_no    INT  NOT NULL,
    origin_no   INT  NOT NULL,
    item_no     INT  NOT NULL,
    word        TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (notebook_id, family, file_no, entry_no, scene_no, origin_no, item_no),
    FOREIGN KEY (notebook_id, family, file_no, entry_no, scene_no, origin_no) REFERENCES content_origins ON DELETE CASCADE
);

-- root_family_logs: one row per graded root family per round — the family's
-- spaced-repetition series. A root family is keyed by (notebook, origin,
-- language, sense); family_key is that key in its one canonical string form
-- (learning.RootFamilyKey.Canonical), the column every read and write matches
-- on. The series is deliberately NOT in learning_logs and has no note/origin
-- foreign key: it never reads or writes a word's Standard/Reverse history, and
-- it doesn't depend on etymology_origins rows that only `migrate import-db`
-- creates.
CREATE TABLE root_family_logs (
    id               BIGSERIAL PRIMARY KEY,
    user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    family_key       TEXT NOT NULL,
    notebook_id      VARCHAR(255) NOT NULL,
    origin           TEXT NOT NULL,
    language         TEXT NOT NULL DEFAULT '',
    sense            TEXT NOT NULL DEFAULT '',
    status           VARCHAR(50) NOT NULL,
    sorted_correctly BOOLEAN NOT NULL,
    meaning_correct  BOOLEAN NOT NULL,
    meaning_answer   TEXT NOT NULL DEFAULT '',
    quality          INT NOT NULL,
    interval_days    INT NOT NULL,
    learned_at       TIMESTAMP NOT NULL,
    created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_root_family_logs_user_notebook ON root_family_logs (user_id, notebook_id);
CREATE INDEX idx_root_family_logs_user_key ON root_family_logs (user_id, family_key);
CREATE TRIGGER root_family_logs_set_updated_at BEFORE UPDATE ON root_family_logs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- root_family_skips: a root family the learner excluded from the quiz (the
-- deliberate Exclude action); deleting the row resumes it.
CREATE TABLE root_family_skips (
    id          BIGSERIAL PRIMARY KEY,
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    family_key  TEXT NOT NULL,
    notebook_id VARCHAR(255) NOT NULL,
    origin      TEXT NOT NULL,
    language    TEXT NOT NULL DEFAULT '',
    sense       TEXT NOT NULL DEFAULT '',
    skipped_at  TIMESTAMP NOT NULL,
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (user_id, family_key)
);
CREATE INDEX idx_root_family_skips_user_notebook ON root_family_skips (user_id, notebook_id);
CREATE TRIGGER root_family_skips_set_updated_at BEFORE UPDATE ON root_family_skips
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
