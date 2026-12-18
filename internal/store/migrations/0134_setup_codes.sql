-- Setup codes (#1070, #4127): made on the Agents screen, used by
-- `mergepace setup --code` on a machine, approved on the screen. Kept here
-- so a code made before a restart, or on another server copy, still works.
-- id is the hash of the code and request the hash of what the machine asks
-- with; owner is the hash of whose code it is (their account, or the
-- browser that made it). code (to show the code to its maker) and tokens
-- (the keys made on Approve, until the machine takes them) are sealed.
CREATE TABLE IF NOT EXISTS setup_codes (
    id        text PRIMARY KEY,
    code      bytea NOT NULL,
    owner     text NOT NULL,
    choice    jsonb NOT NULL,
    made      timestamptz NOT NULL,
    expires   timestamptz NOT NULL,
    state     text NOT NULL,
    request   text UNIQUE,
    machine   text NOT NULL DEFAULT '',
    from_addr text NOT NULL DEFAULT '',
    used      timestamptz,
    tokens    bytea,
    problem   text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS setup_codes_owner ON setup_codes (owner, expires);
CREATE INDEX IF NOT EXISTS setup_codes_expires ON setup_codes (expires);
