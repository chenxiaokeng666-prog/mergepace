-- mergepace: no transaction
-- The claims each account took in a repository (#1392): AccountClaimed
-- asks whether an account (maker_id) ever claimed there, so the connector
-- can say a repository was removed rather than unseen. Without this index
-- that read goes through every saved claim of the repository. Built
-- CONCURRENTLY because events is large and keeps being written, so this
-- file runs outside a transaction, one statement at a time, and every
-- statement must be safe to run again. A build that failed half way leaves
-- an invalid index behind: drop it first.
DROP INDEX CONCURRENTLY IF EXISTS events_claim_maker;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_claim_maker ON events (lower(repo), maker_id) WHERE kind = 'claim_granted';
