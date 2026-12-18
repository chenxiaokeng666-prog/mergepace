-- mergepace: no transaction
-- An event that names a person (by_person) keeps their account ID (#2335),
-- so "Delete my account" renames that account's events by the ID, and
-- someone signing in again with the same login keeps their new ones. 0 is
-- not known: rows saved before this file, and those an older copy writes
-- during a rolling deploy, get 0 and are still renamed by login.
-- A constant default adds the column without rewriting the table.
-- The index is built CONCURRENTLY because events is large and keeps being
-- written, so this file runs outside a transaction, one statement at a
-- time, and every statement must be safe to run again.
ALTER TABLE events ADD COLUMN IF NOT EXISTS account_id bigint NOT NULL DEFAULT 0;
-- A build that failed half way leaves an invalid index behind: drop it first.
DROP INDEX CONCURRENTLY IF EXISTS events_by_person_account;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_by_person_account ON events (account_id) WHERE by_person;
