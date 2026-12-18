-- mergepace: no transaction
-- Deleting an organization's data, follow-ups of #2189 (#2204):
--   * a stage too slow to count leaves the total unknown (total_unknown),
--     and the pages say "Deleting…" with no number. It has a default and
--     no rewrite, so adding it is quick;
--   * new_keys' rows of one organization are found through an index, as
--     the other tables matched by the first part of the repository's name
--     are (0067);
--   * org_repos_org (one organization's rows holding a place) goes:
--     org_repos_org_all (0068) serves the same queries, with the rows
--     freed since read and passed over (a few per organization), and one
--     index fewer to keep up on every take-on.
-- Built CONCURRENTLY because these tables keep being written, so this file
-- runs outside a transaction, one statement at a time; a build that
-- failed half way leaves an invalid index behind, so it is dropped first.
ALTER TABLE org_deletes ADD COLUMN IF NOT EXISTS total_unknown boolean NOT NULL DEFAULT false;
DROP INDEX CONCURRENTLY IF EXISTS new_keys_org;
CREATE INDEX CONCURRENTLY IF NOT EXISTS new_keys_org ON new_keys (lower(split_part(repo, '/', 1)));
DROP INDEX CONCURRENTLY IF EXISTS org_repos_org;
