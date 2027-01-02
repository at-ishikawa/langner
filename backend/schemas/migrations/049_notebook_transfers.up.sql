-- Notebook ownership transfers and the admin account.
--
-- users.is_admin marks the account that takes over notebooks handed to "the
-- admin" (langner notebooks transfer --admin), e.g. a published notebook other
-- learners study whose owner is deleting their account. It is set with
-- `langner-admin users set-admin <username>`; accounts store no email, so the
-- admin is named by username.
--
-- notebook_transfers holds pending requests to hand a notebook to another
-- user, who accepts or declines. One request per notebook; it goes with the
-- notebook or either account.
ALTER TABLE users ADD COLUMN is_admin BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE notebook_transfers (
    notebook_id  VARCHAR(255) PRIMARY KEY REFERENCES notebooks(notebook_id) ON DELETE CASCADE,
    from_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    to_user_id   BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK (from_user_id <> to_user_id)
);
CREATE INDEX notebook_transfers_to_user_idx ON notebook_transfers (to_user_id);
CREATE INDEX notebook_transfers_from_user_idx ON notebook_transfers (from_user_id);

-- Like every other table: reachable only by the server's own database role.
ALTER TABLE notebook_transfers ENABLE ROW LEVEL SECURITY;
