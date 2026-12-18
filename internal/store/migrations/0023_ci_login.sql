-- CI sign-in with identity tokens (#564, docs/design/launch, "CI jobs sign
-- in to Mergepace without a key"). Each identity token is exchanged once,
-- and each start gets one key: a row is kept until both its token and its
-- start can no longer be used (expires), so several server copies refuse
-- the same token or start alike.
CREATE TABLE IF NOT EXISTS ci_logins (
    token_id text NOT NULL,          -- the token's issuer and ID
    repo     text NOT NULL,
    start_id text NOT NULL,
    at       timestamptz NOT NULL,
    expires  timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS ci_logins_token ON ci_logins (token_id);
CREATE UNIQUE INDEX IF NOT EXISTS ci_logins_start ON ci_logins (lower(repo), start_id);
CREATE INDEX IF NOT EXISTS ci_logins_expires ON ci_logins (expires);
-- A CI job names its run, not its start: find the start by its run ID.
CREATE INDEX IF NOT EXISTS launcher_starts_run_id ON launcher_starts (run_id) WHERE run_id <> '';
