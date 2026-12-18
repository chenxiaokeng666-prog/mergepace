-- mergepace: no transaction
-- The key behind each claim (#520): claim_granted events keep the nonce of
-- the key that took the claim (the nonce approvals through it are bound
-- to), so a key that claimed a task in a repository can't approve there
-- under another name. Older events have none ('') and stay unknown by key.
-- The index is built CONCURRENTLY because events is large and keeps being
-- written, so this file runs outside a transaction, one statement at a
-- time, and every statement must be safe to run again. A build that failed
-- half way leaves an invalid index behind: drop it first.
ALTER TABLE events ADD COLUMN IF NOT EXISTS holder text NOT NULL DEFAULT '';
DROP INDEX CONCURRENTLY IF EXISTS events_claim_holder;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_claim_holder ON events (lower(repo), holder) WHERE kind = 'claim_granted' AND holder <> '';
