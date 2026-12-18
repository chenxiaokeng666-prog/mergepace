-- mergepace: no transaction
-- Deleting an organization's data (#2027, follow-ups of #1906):
--   * a deletion whose batch fails waits (retry_after, longer after each
--     failure in a row) so the other due deletions go first;
--   * the total shown is counted one stage per batch (count_stage: the
--     next stage to count; NULL once counted, or for a deletion counted
--     whole before this change);
--   * one last pass over every stage (last_pass) finds rows saved while it
--     ran.
-- These columns have defaults and no rewrite, so adding them is quick.
ALTER TABLE org_deletes ADD COLUMN IF NOT EXISTS retry_after timestamptz;
ALTER TABLE org_deletes ADD COLUMN IF NOT EXISTS fails integer NOT NULL DEFAULT 0;
ALTER TABLE org_deletes ADD COLUMN IF NOT EXISTS count_stage integer;
ALTER TABLE org_deletes ADD COLUMN IF NOT EXISTS last_pass boolean NOT NULL DEFAULT false;
-- The organizations of a worker key's repositories (repos), in lower case,
-- so the keys naming one of an organization's repositories are found
-- through an index rather than by reading every key.
CREATE OR REPLACE FUNCTION repo_orgs(repos text[]) RETURNS text[]
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS 'SELECT ARRAY(SELECT lower(split_part(r, ''/'', 1)) FROM unnest(repos) AS r)';
-- The stages of the deletion that match an organization's rows by the
-- first part of the repository's name find them here instead of reading
-- the whole table each batch. Built CONCURRENTLY because these tables keep
-- being written, so this file runs outside a transaction, one statement at
-- a time; a build that failed half way leaves an invalid index behind, so
-- each is dropped first.
DROP INDEX CONCURRENTLY IF EXISTS agent_tokens_repo_orgs;
CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_tokens_repo_orgs ON agent_tokens USING gin (repo_orgs(repos));
DROP INDEX CONCURRENTLY IF EXISTS notifications_org;
CREATE INDEX CONCURRENTLY IF NOT EXISTS notifications_org ON notifications (lower(split_part(repo, '/', 1)));
DROP INDEX CONCURRENTLY IF EXISTS usage_reservations_org;
CREATE INDEX CONCURRENTLY IF NOT EXISTS usage_reservations_org ON usage_reservations (lower(split_part(repo, '/', 1)));
DROP INDEX CONCURRENTLY IF EXISTS worker_waits_org_lower;
CREATE INDEX CONCURRENTLY IF NOT EXISTS worker_waits_org_lower ON worker_waits (lower(split_part(repo, '/', 1)));
DROP INDEX CONCURRENTLY IF EXISTS usage_buckets_repo_org;
CREATE INDEX CONCURRENTLY IF NOT EXISTS usage_buckets_repo_org ON usage_buckets (lower(split_part(level_key, '/', 1)))
    WHERE level_kind IN ('repository', 'repo');
