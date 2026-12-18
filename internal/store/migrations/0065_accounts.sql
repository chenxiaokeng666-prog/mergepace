-- Accounts and their sign-in methods (#978; docs/design/access, "Data",
-- build order step 1). An account is the person in Mergepace, with a
-- stable ID; each sign-in method on it is an identity, keyed by the
-- provider config, its issuer (for GitHub, the GitHub address) and the
-- provider's stable subject ID (for GitHub, the user ID as text), never an
-- email or a login. Signing in with GitHub finds the account by its
-- identity, or makes both (store.DB.SaveSignIn).
CREATE TABLE IF NOT EXISTS accounts (
    id             bigserial PRIMARY KEY,
    display_name   text NOT NULL,
    created        timestamptz NOT NULL,
    -- When the person last pressed "Sign out everywhere": connector
    -- sign-ins approved before it are refused (store.DB.SpendCode).
    sessions_ended timestamptz
);
CREATE TABLE IF NOT EXISTS identities (
    id              bigserial PRIMARY KEY,
    account_id      bigint NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    provider_config text NOT NULL,
    issuer          text NOT NULL,
    subject         text NOT NULL,
    display         text NOT NULL,
    linked_at       timestamptz NOT NULL,
    UNIQUE (provider_config, issuer, subject)
);
CREATE INDEX IF NOT EXISTS identities_account ON identities (account_id);
-- Connector sign-ins find the person's account by their code host ID.
CREATE INDEX IF NOT EXISTS identities_subject ON identities (provider_config, subject);

-- Web sessions belong to an account, and end after idle_until without a
-- request (2 hours). Nullable, so older copies (which don't name them)
-- keep working: a row without idle_until ends at expires, and one without
-- account_id is found by user_id.
ALTER TABLE sign_in_sessions ADD COLUMN IF NOT EXISTS account_id bigint;
ALTER TABLE sign_in_sessions ADD COLUMN IF NOT EXISTS idle_until timestamptz;
-- Where it was signed in, coarsely ("Firefox on Linux": auth.DeviceOf),
-- for the account page.
ALTER TABLE sign_in_sessions ADD COLUMN IF NOT EXISTS device text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS sign_in_sessions_account ON sign_in_sessions (account_id, created) WHERE account_id IS NOT NULL;
-- For the sweep (DeleteExpiredSignIns), which deletes idle sessions too.
CREATE INDEX IF NOT EXISTS sign_in_sessions_idle ON sign_in_sessions (idle_until) WHERE idle_until IS NOT NULL;

-- One row per sign-in in a session: which identity, through which
-- provider and when, and the groups that sign-in brought (none for a code
-- host). Gone with its session.
CREATE TABLE IF NOT EXISTS session_signins (
    session_hash    text NOT NULL REFERENCES sign_in_sessions (id) ON DELETE CASCADE,
    identity_id     bigint NOT NULL REFERENCES identities (id) ON DELETE CASCADE,
    provider_config text NOT NULL,
    signed_in_at    timestamptz NOT NULL,
    groups          text[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (session_hash, identity_id)
);
CREATE INDEX IF NOT EXISTS session_signins_identity ON session_signins (identity_id);

-- Connector sessions (the MCP sign-in's grants) belong to an account and
-- are bound to the code host identity they were approved with.
ALTER TABLE oauth_grants ADD COLUMN IF NOT EXISTS account_id bigint;
ALTER TABLE oauth_grants ADD COLUMN IF NOT EXISTS identity_id bigint;
-- The name the agent app registered with (outside text, at most 60
-- characters), for the account page.
ALTER TABLE oauth_grants ADD COLUMN IF NOT EXISTS app text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS oauth_grants_account ON oauth_grants (account_id) WHERE account_id IS NOT NULL;
