-- Account changes (#5331, part 6 of #982; docs/design/access/README.md,
-- "1. Who are you?": "Linking and unlinking are audited, and show a
-- notice on the next sign-in"): one row per sign-in method linked to,
-- unlinked from or moved to an account, kept as long as the audit
-- (store.AuditKeep) and at most store.MaxAccountChanges per account
-- (oldest first out). Gone with the account.
--   * kind is linked, unlinked or moved;
--   * method is the sign-in method as the notice names it ("GitHub",
--     "fabrikam's company sign-in"), display the identity's name shown (a
--     login, a name the provider gave): text shown only, never a key;
--   * at is when it changed; noticed_at when the notice was first shown
--     on a sign-in after it (null until then).
CREATE TABLE IF NOT EXISTS account_changes (
    id         bigserial PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('linked', 'unlinked', 'moved')),
    method     text NOT NULL,
    display    text NOT NULL,
    at         timestamptz NOT NULL,
    noticed_at timestamptz
);
CREATE INDEX IF NOT EXISTS account_changes_account ON account_changes (account_id, at DESC, id DESC);
CREATE INDEX IF NOT EXISTS account_changes_at ON account_changes (at);
