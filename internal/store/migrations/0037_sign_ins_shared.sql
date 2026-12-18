-- What a browser or the CLI may bring back to another server copy (#918),
-- so nothing relies on landing on the same copy and a restart signs nobody
-- out. IDs are SHA-256 hashes (hex) of what the browser or CLI holds;
-- secrets (GitHub tokens, access keys, OAuth answers) are sealed with the
-- server's sealer before they get here. Rows past their end are deleted by
-- the sweep (DeleteExpiredSignIns).

-- Sign-ins with GitHub: the person and their GitHub token.
CREATE TABLE IF NOT EXISTS sign_in_sessions (
    id      text PRIMARY KEY,
    user_id bigint NOT NULL,
    login   text NOT NULL,
    token   bytea NOT NULL,
    created timestamptz NOT NULL,
    expires timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS sign_in_sessions_user ON sign_in_sessions (user_id, created);
CREATE INDEX IF NOT EXISTS sign_in_sessions_expires ON sign_in_sessions (expires);

-- Web password sessions: pw is an HMAC of the password each was made
-- with, keyed by the session ID (never stored), so changing the password
-- ends them and a copy of the table can't be used to guess the password.
CREATE TABLE IF NOT EXISTS password_sessions (
    id      text PRIMARY KEY,
    pw      bytea NOT NULL,
    expires timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS password_sessions_expires ON password_sessions (expires);

-- Wrong web password tries per address (the latest ones, oldest first).
CREATE TABLE IF NOT EXISTS password_tries (
    addr    text PRIMARY KEY,
    times   timestamptz[] NOT NULL,
    blocked timestamptz NOT NULL
);

-- mergepace login codes waiting for their CLI: the access keys, sealed.
CREATE TABLE IF NOT EXISTS cli_codes (
    id        text PRIMARY KEY,
    tokens    bytea NOT NULL,
    challenge text NOT NULL,
    expires   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS cli_codes_expires ON cli_codes (expires);

-- Device-code sign-ins (mergepace login --code). tokens is set (sealed)
-- once approved.
CREATE TABLE IF NOT EXISTS device_codes (
    id        text PRIMARY KEY,
    user_code text NOT NULL UNIQUE,
    machine   text NOT NULL,
    from_addr text NOT NULL,
    role      text NOT NULL,
    both_keys boolean NOT NULL,
    asked     timestamptz NOT NULL,
    expires   timestamptz NOT NULL,
    interval_ms bigint NOT NULL,
    last_poll timestamptz,
    tokens    bytea
);
CREATE INDEX IF NOT EXISTS device_codes_expires ON device_codes (expires);

-- Device codes asked for ('ask') and wrong codes typed ('try') per address.
CREATE TABLE IF NOT EXISTS device_counts (
    kind text NOT NULL,
    addr text NOT NULL,
    at   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS device_counts_addr ON device_counts (kind, addr, at);
CREATE INDEX IF NOT EXISTS device_counts_at ON device_counts (at);

-- "A key was made with a code" notes, for the person's next page.
CREATE TABLE IF NOT EXISTS device_notices (
    owner text NOT NULL,
    note  text NOT NULL,
    at    timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS device_notices_owner ON device_notices (owner, at);

-- Access keys just made, waiting to be shown once.
CREATE TABLE IF NOT EXISTS new_keys (
    id          text PRIMARY KEY,
    token       bytea NOT NULL,
    key_expires timestamptz NOT NULL,
    repo        text NOT NULL,
    login       text NOT NULL,
    user_id     bigint NOT NULL,
    made        timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS new_keys_made ON new_keys (made);

-- The MCP connector's used authorization codes, and its sign-ins (grants)
-- with their latest refresh generation.
CREATE TABLE IF NOT EXISTS oauth_codes (
    id      text PRIMARY KEY,
    user_id bigint NOT NULL,
    expires timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS oauth_codes_user ON oauth_codes (user_id, expires);
CREATE INDEX IF NOT EXISTS oauth_codes_expires ON oauth_codes (expires);
CREATE TABLE IF NOT EXISTS oauth_grants (
    id      text PRIMARY KEY,
    user_id bigint NOT NULL,
    gen     integer NOT NULL,
    created timestamptz NOT NULL,
    expires timestamptz NOT NULL,
    last    bytea,
    last_at timestamptz,
    ended   boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS oauth_grants_user ON oauth_grants (user_id, created);
CREATE INDEX IF NOT EXISTS oauth_grants_expires ON oauth_grants (expires);
