-- The content-creating requests (pull requests, issues, comments,
-- reviews) each code host account made, as webhooks report them (#3377):
-- one row per write, so every server copy counts the writes any copy got
-- and a restart keeps them. login is lower case. Rows not after an hour
-- before the newest write noted are deleted as writes come, and at most
-- a cap of accounts and of writes per account are kept
-- (store.DB.NoteAccountWrite).
CREATE TABLE IF NOT EXISTS account_writes (
    id    bigserial PRIMARY KEY,
    login text NOT NULL,
    at    timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS account_writes_login_at ON account_writes (login, at);
CREATE INDEX IF NOT EXISTS account_writes_at ON account_writes (at);
