-- pronunciation_audio: AI-generated pronunciation of an etymology root (e.g.
-- Latin "facere", Greek "logos"). Generated once, on the first play anywhere,
-- with the playing learner's own LLM key, then shared by ALL users — so it is
-- deliberately not per-user and has no user foreign key.
--
-- A root is keyed by (language, text) in normalized form: language trimmed and
-- lower-cased, text trimmed and Unicode NFC (pronunciation.NormalizeKey), the
-- form every read and write matches on. Concurrent first plays insert with
-- ON CONFLICT DO NOTHING and re-read, so one row is stored.
CREATE TABLE pronunciation_audio (
    id         BIGSERIAL PRIMARY KEY,
    language   TEXT NOT NULL,
    text       TEXT NOT NULL,
    mime_type  VARCHAR(64) NOT NULL,
    audio      BYTEA NOT NULL,
    provider   VARCHAR(32) NOT NULL,
    model      VARCHAR(128) NOT NULL,
    voice      VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (language, text)
);
