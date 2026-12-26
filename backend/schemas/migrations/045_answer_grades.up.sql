-- answer_grades: one row per graded answer of the normal quizzes — Word →
-- Meaning ("standard"), Meaning → Word ("reverse"), Word → Sentence
-- ("sentence") and the typed meaning of a Roots round ("root_family") —
-- written where the attempt is saved and linked to it (learning_logs or
-- root_family_logs). It keeps what the attempt row does not: the learner's
-- answer, what it was graded against, how it was graded (the model's verdict
-- and reason, or the deterministic rule that settled it without the model),
-- which provider / model / prompt version graded it, and whether the learner
-- overrode the verdict (Mark as correct / incorrect). It is the labelled data
-- `langner-admin eval export` turns into grader test cases. Relearn saves
-- nothing, so it writes no row here.
--
-- A separate table keyed by the attempt: it never changes a learning log or how
-- a word's series is read or written. Deleting a log keeps its grade (the link
-- is cleared).
CREATE TABLE answer_grades (
    id                    BIGSERIAL PRIMARY KEY,
    user_id               BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    quiz_type             VARCHAR(32) NOT NULL,
    notebook_id           VARCHAR(255) NOT NULL,
    -- The item: the word; for root_family the origin, with its language and
    -- sense.
    expression            TEXT NOT NULL,
    origin_language       TEXT NOT NULL DEFAULT '',
    origin_sense          TEXT NOT NULL DEFAULT '',
    -- What the answer was graded against: the stored meaning, the forms a
    -- reverse card accepts, and the example sentences sent to the grader.
    reference_meaning     TEXT NOT NULL,
    accepted_forms        TEXT[] NOT NULL DEFAULT '{}',
    contexts              TEXT[] NOT NULL DEFAULT '{}',
    answer                TEXT NOT NULL,
    -- Meaning → Word: the first answer, classified as a synonym, before the
    -- learner's retry (answer); empty otherwise.
    first_answer          TEXT NOT NULL DEFAULT '',
    -- model, or the deterministic rule: matcher, empty_answer, skipped,
    -- no_group.
    graded_by             VARCHAR(32) NOT NULL,
    grader_correct        BOOLEAN NOT NULL,
    grader_classification VARCHAR(32) NOT NULL DEFAULT '',
    grader_reason         TEXT NOT NULL DEFAULT '',
    provider              VARCHAR(32) NOT NULL DEFAULT '',
    model                 VARCHAR(128) NOT NULL DEFAULT '',
    prompt_version        VARCHAR(32) NOT NULL DEFAULT '',
    -- graded_correct is the verdict the attempt was saved with (after app
    -- rules such as a synonym accepted on retry); final_correct is that, or
    -- the learner's override while overridden_at is set.
    graded_correct        BOOLEAN NOT NULL,
    final_correct         BOOLEAN NOT NULL,
    overridden_at         TIMESTAMP,
    learning_log_id       BIGINT REFERENCES learning_logs(id) ON DELETE SET NULL,
    root_family_log_id    BIGINT REFERENCES root_family_logs(id) ON DELETE SET NULL,
    created_at            TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- The export reads one user's rows in (created_at, id) pages.
CREATE INDEX idx_answer_grades_user_created ON answer_grades (user_id, created_at, id);
-- Mark as correct / incorrect and Undo find the row by its attempt.
CREATE UNIQUE INDEX idx_answer_grades_learning_log ON answer_grades (learning_log_id) WHERE learning_log_id IS NOT NULL;
CREATE UNIQUE INDEX idx_answer_grades_root_family_log ON answer_grades (root_family_log_id) WHERE root_family_log_id IS NOT NULL;
