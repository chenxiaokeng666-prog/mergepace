-- mergepace: no transaction
-- The reports that hold a launcher for the code host's API limit (#573,
-- #1405): the dispatcher reads them for each repository on every run
-- (store.DB.CodeHostLimits), so it finds them here instead of reading
-- every report of the repository's last day. Built CONCURRENTLY because
-- usage_reports keeps being written, so this file runs outside a
-- transaction, one statement at a time, and every statement must be safe to
-- run again. A build that failed half way leaves an invalid index behind:
-- drop it first.
DROP INDEX CONCURRENTLY IF EXISTS usage_reports_code_host_limit;
CREATE INDEX CONCURRENTLY IF NOT EXISTS usage_reports_code_host_limit ON usage_reports (lower(repo), received_at)
    WHERE end_reason = 'code_host_limit' AND start_id <> '' AND ignored_at IS NULL;
