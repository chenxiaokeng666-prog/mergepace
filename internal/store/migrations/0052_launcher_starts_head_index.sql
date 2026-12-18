-- mergepace: no transaction
-- The starts for given heads of a repository (#1587): store.DB.HeadStarts
-- reads them by head, so it finds them here instead of reading every start
-- of the repository through the (lower(repo), at) index. Built
-- CONCURRENTLY because launcher_starts keeps being written, so this file
-- runs outside a transaction, one statement at a time, and every statement
-- must be safe to run again. A build that failed half way leaves an invalid
-- index behind: drop it first.
DROP INDEX CONCURRENTLY IF EXISTS launcher_starts_repo_head;
CREATE INDEX CONCURRENTLY IF NOT EXISTS launcher_starts_repo_head ON launcher_starts (lower(repo), head);
