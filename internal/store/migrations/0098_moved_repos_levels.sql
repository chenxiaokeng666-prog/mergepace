-- mergepace: no transaction
-- Where each repository is now (#3082): RenameRepo saves the organization
-- (owner, in lower case) a repository's rename or transfer put it in, by
-- its code host and ID. Deleting an organization's data keeps the budget
-- buckets of a repository whose row names another owner: before this, a
-- repository that moved out and had no settings, launcher, project or
-- connection since couldn't be told from one still in the organization,
-- and its buckets were deleted with the organization's. One row per
-- repository ever renamed or moved; a repository moved before this
-- migration has none (nothing saved says where it went). Named
-- *_levels.sql, as 0093, 0095 and 0096, which add the column it indexes.
CREATE TABLE IF NOT EXISTS moved_repos (
    host    text NOT NULL,
    repo_id text NOT NULL,
    owner   text NOT NULL,
    at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (host, repo_id)
);
CREATE INDEX IF NOT EXISTS moved_repos_owner ON moved_repos (owner);
-- The deletion's check for a reservation of the same repository under
-- another owner's name matches its key in any case: through this index
-- rather than by reading every reservation for each key. Built
-- CONCURRENTLY because reservations keep being written, so this file runs
-- outside a transaction; a build that failed half way leaves an invalid
-- index behind, so it is dropped first.
DROP INDEX CONCURRENTLY IF EXISTS usage_reservations_repo_key_lower;
CREATE INDEX CONCURRENTLY IF NOT EXISTS usage_reservations_repo_key_lower ON usage_reservations (lower(repo_key)) WHERE repo_key <> '';
