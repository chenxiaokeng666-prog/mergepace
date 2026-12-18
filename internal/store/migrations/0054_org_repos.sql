-- mergepace: no transaction
-- The repositories Mergepace has taken on, per organization (#1569, the
-- launch design's "Limits per organization on a shared server"): a
-- repository is recorded the first time Mergepace serves it, counted and
-- added under its organization's advisory lock (store.DB.TakeOnRepo), so
-- two copies never both add an organization's last one. "Stop using
-- Mergepace" frees its place (store.DB.FreeRepo), removing the app drops
-- it (store.DB.DropRepos). repo and org are lower case: repo is
-- owner/name, org its owner.
CREATE TABLE IF NOT EXISTS org_repos (
    repo  text PRIMARY KEY,
    org   text NOT NULL,
    taken timestamptz NOT NULL,
    -- Set by "Stop using Mergepace": the repository holds no place, and
    -- deliveries from the code host don't take it back (only using
    -- Mergepace there again does).
    freed timestamptz
);
CREATE INDEX IF NOT EXISTS org_repos_org ON org_repos (org) WHERE freed IS NULL;
-- Nothing is taken away: the repositories a server already uses are taken
-- on now, so none of them is refused after the upgrade, even above the
-- cap. In use means saved settings, an access or worker key not cancelled
-- or expired, a launcher, or an agent pull request in the last 90 days
-- (repositories served only by the merge rules check and merging). Rows
-- marked gone (repo_id '-', old names of renamed repositories) aren't.
INSERT INTO org_repos (repo, org, taken)
    SELECT DISTINCT r, split_part(r, '/', 1), now() FROM (
        SELECT lower(repo) AS r FROM repo_settings WHERE repo_id <> '-'
        UNION SELECT lower(repo) FROM agent_tokens
            WHERE cancelled IS NULL AND expires > now() AND repo_id <> '-' AND repo <> ''
        UNION SELECT lower(unnest(repos)) FROM agent_tokens
            WHERE cancelled IS NULL AND expires > now()
        UNION SELECT lower(repo) FROM launchers WHERE repo_id <> '-'
        UNION SELECT lower(repo) FROM stats_pulls WHERE opened > now() - interval '90 days'
    ) used
    WHERE split_part(r, '/', 1) <> '' AND split_part(r, '/', 2) <> '' AND split_part(r, '/', 3) = ''
    ON CONFLICT (repo) DO NOTHING;
-- The per-organization counts of the caps on keys and launchers
-- (store.go orgKeysCount, checkOrgLaunchers) and of waiting slots
-- (store.DB.JoinWait) find the organization's rows here instead of
-- scanning every row (#1564, #1594 follow-ups). Built CONCURRENTLY because
-- these tables keep being written, so this file runs outside a
-- transaction, one statement at a time; a build that failed half way
-- leaves an invalid index behind, so each is dropped first.
DROP INDEX CONCURRENTLY IF EXISTS agent_tokens_org;
CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_tokens_org ON agent_tokens (lower(split_part(repo, '/', 1)));
DROP INDEX CONCURRENTLY IF EXISTS launchers_org;
CREATE INDEX CONCURRENTLY IF NOT EXISTS launchers_org ON launchers (lower(split_part(repo, '/', 1)));
DROP INDEX CONCURRENTLY IF EXISTS worker_waits_org;
CREATE INDEX CONCURRENTLY IF NOT EXISTS worker_waits_org ON worker_waits (split_part(repo, '/', 1), until);
