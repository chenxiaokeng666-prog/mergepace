-- A repository's buckets kept under a name it had before a rename made
-- before migration 0095 (#2958): 0095 moved only the buckets under the
-- names in use then, so those days stopped counting toward the
-- repository's own budget. The reservations made under such a name keep
-- the repository's key they were made with: a name that is no
-- repository's name now and whose reservations name one key (a valid
-- repository key: host:ID, with a known ID) has its buckets moved to that
-- key, added to any already there. A name in use now (0095 moved its
-- buckets, or it has more than one key) or with more than one key stays
-- as it is: it keeps counting where it counts now, so nothing gets looser.
-- Named *_levels.sql, as 0093 and 0095, which add the column it reads.

CREATE TEMPORARY TABLE repo_budget_old_keys ON COMMIT DROP AS
SELECT lower(repo) AS name, lower(min(repo_key)) AS k FROM usage_reservations
WHERE repo_key <> '' AND repo_key LIKE '%_:_%' AND repo_key NOT LIKE '%:-' AND repo_key !~ '[/[:space:]]'
    AND lower(repo) NOT IN (
        SELECT lower(repo) FROM repo_settings
        UNION SELECT lower(repo_name) FROM project_repos WHERE repo_name <> '')
GROUP BY lower(repo) HAVING count(DISTINCT lower(repo_key)) = 1;

INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported, assumed)
SELECT 'repo', m.k, b.tier, b.bucket, sum(b.reported), sum(b.assumed)
FROM usage_buckets b JOIN repo_budget_old_keys m ON lower(b.level_key) = m.name
WHERE b.level_kind = 'repo'
GROUP BY m.k, b.tier, b.bucket
ON CONFLICT (level_kind, lower(level_key), tier, bucket) DO UPDATE SET
    reported = usage_buckets.reported + EXCLUDED.reported, assumed = usage_buckets.assumed + EXCLUDED.assumed;

DELETE FROM usage_buckets b USING repo_budget_old_keys m
WHERE b.level_kind = 'repo' AND lower(b.level_key) = m.name;
