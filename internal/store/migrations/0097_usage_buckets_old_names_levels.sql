-- Migration 0096 again, with a name a launcher or a repository's
-- connection uses now counted as in use too (#3011): 0096 counted only
-- the names in repo_settings and project_repos, so another repository
-- that has the old name now and only a launcher row had its buckets under
-- that name moved to the old repository's key, and its own budget counted
-- less. 0096 has run, so it isn't changed; this moves what is still kept
-- under an old name (a rename since 0096) by the stricter rule. A name in
-- use now, or with more than one key, stays as it is: it keeps counting
-- where it counts now, so nothing gets looser. What 0096 already moved
-- stays where it is: it can't be told apart from the key's own usage.
-- Named *_levels.sql, as 0093, 0095 and 0096, which add the columns it reads.

CREATE TEMPORARY TABLE usage_buckets_old_keys ON COMMIT DROP AS
SELECT lower(repo) AS name, lower(min(repo_key)) AS k FROM usage_reservations
WHERE repo_key <> '' AND repo_key LIKE '%_:_%' AND repo_key NOT LIKE '%:-' AND repo_key !~ '[/[:space:]]'
    AND lower(repo) NOT IN (
        SELECT lower(repo) FROM repo_settings
        UNION SELECT lower(repo_name) FROM project_repos WHERE repo_name <> ''
        UNION SELECT lower(repo) FROM launchers
        UNION SELECT lower(repo) FROM connections WHERE level = 'repo')
GROUP BY lower(repo) HAVING count(DISTINCT lower(repo_key)) = 1;

INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported, assumed)
SELECT 'repo', m.k, b.tier, b.bucket, sum(b.reported), sum(b.assumed)
FROM usage_buckets b JOIN usage_buckets_old_keys m ON lower(b.level_key) = m.name
WHERE b.level_kind = 'repo'
GROUP BY m.k, b.tier, b.bucket
ON CONFLICT (level_kind, lower(level_key), tier, bucket) DO UPDATE SET
    reported = usage_buckets.reported + EXCLUDED.reported, assumed = usage_buckets.assumed + EXCLUDED.assumed;

DELETE FROM usage_buckets b USING usage_buckets_old_keys m
WHERE b.level_kind = 'repo' AND lower(b.level_key) = m.name;
