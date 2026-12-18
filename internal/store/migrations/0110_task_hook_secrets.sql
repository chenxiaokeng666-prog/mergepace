-- The signed webhook that adds and removes tasks (#254; tasks design,
-- "Webhook intake"). Each repository has at most one secret: id is the
-- repository in lower case, secret is the secret sealed with the server
-- key (secret.Sealer.Seal, bound to "task-hook:" and id), never the
-- secret itself. Rotating replaces the row, so the old secret stops at
-- once.
CREATE TABLE IF NOT EXISTS task_hook_secrets (
    id      text PRIMARY KEY,
    secret  bytea NOT NULL,
    made_at timestamptz NOT NULL
);

-- The signatures of the requests already acted on, so the same signed
-- request sent again within the 5 minutes its timestamp allows does
-- nothing (store.DB.FirstTaskHookRequest). Rows older than that are
-- deleted when a new one is saved.
CREATE TABLE IF NOT EXISTS task_hook_seen (
    repo_key text NOT NULL,
    sig      text NOT NULL,
    seen_at  timestamptz NOT NULL,
    PRIMARY KEY (repo_key, sig)
);

CREATE INDEX IF NOT EXISTS task_hook_seen_at ON task_hook_seen (seen_at);
