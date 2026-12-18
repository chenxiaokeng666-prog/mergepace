-- mergepace: no transaction
-- One pull request's or one task's events, read without scanning the
-- repository's (the stats worker). Built CONCURRENTLY because events is
-- large and keeps being written, so this file runs outside a transaction,
-- one statement at a time, and every statement must be safe to run again.
-- A build that failed half way leaves an invalid index behind: drop it
-- first, so a run after a crash builds it again.
DROP INDEX CONCURRENTLY IF EXISTS events_repo_pr;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_repo_pr ON events (lower(repo), pr, at, id) WHERE pr <> 0;
DROP INDEX CONCURRENTLY IF EXISTS events_repo_task;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_repo_task ON events (lower(repo), task, at, id) WHERE task <> '';
