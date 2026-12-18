-- mergepace: no transaction
-- The audit log read from the database (store.DB.AuditEvents, #5083): a
-- repository's events of the audit kinds for 400 days, newest first, one
-- short read per kind. The kinds stay in Go (events.AuditKinds), so a new
-- one needs no new index.
-- The index is built CONCURRENTLY because events is large and keeps being
-- written, so this file runs outside a transaction, one statement at a
-- time, and every statement must be safe to run again.
-- A build that failed half way leaves an invalid index behind: drop it first.
DROP INDEX CONCURRENTLY IF EXISTS events_audit;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_audit ON events (lower(repo), kind, at DESC, id DESC);
