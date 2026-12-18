-- A repository's own usage budget goes by its level key (host:repo_id),
-- not its name (#2899): its buckets are kept under the key, and its open
-- reservations and runs are matched by the key they were made with, so a
-- rename or transfer doesn't stop them counting. Rows whose key isn't
-- known stay under the name and are matched by name, as before.

-- A run's reservations by its repository's key: finds the names a run
-- started before a rename was reserved under.
CREATE INDEX IF NOT EXISTS usage_reservations_repo_key ON usage_reservations (repo_key, start_id) WHERE repo_key <> '';

-- The one key each name has today: its settings row, else its project row
-- (as migration 0093 and reservationKeys read it); a name with two keys
-- gets none.
CREATE TEMPORARY TABLE repo_budget_keys ON COMMIT DROP AS
SELECT name, min(k) AS k FROM (
        SELECT lower(repo) AS name, host || ':' || repo_id AS k FROM repo_settings
            WHERE host <> '' AND repo_id NOT IN ('', '-')
        UNION SELECT lower(repo_name), host || ':' || repo_id FROM project_repos WHERE repo_name <> ''
    ) n GROUP BY name HAVING count(DISTINCT k) = 1;

-- Open reservations made without the repository's key get it now.
UPDATE usage_reservations r SET repo_key = m.k FROM repo_budget_keys m
WHERE r.released_at IS NULL AND r.repo_key = '' AND lower(r.repo) = m.name;

-- An open reservation's project (migration 0093 and reservationKeys before
-- #2899) was looked up without checking that it is of the organization the
-- repository was in: a project row left from before a transfer named the
-- old organization's project, and that organization. Where the project's
-- organization is known to have another login than the repository's
-- owner, the project is dropped and the organization taken from the
-- owner's login (the one organization with it, else none: matched by
-- name).
UPDATE usage_reservations r SET project_key = '', org_key = coalesce((SELECT min(k) FROM (
        SELECT DISTINCT host || ':' || owner_id AS k FROM orgs
            WHERE lower(owner_login) = lower(split_part(r.repo, '/', 1)) AND owner_login <> '') o HAVING count(*) = 1), '')
FROM projects p, orgs o
WHERE r.released_at IS NULL AND r.project_key <> '' AND p.id::text = r.project_key
    AND o.host = p.host AND o.owner_id = p.owner_id AND o.owner_login <> ''
    AND lower(o.owner_login) <> lower(split_part(r.repo, '/', 1))
    AND r.org_key = p.host || ':' || p.owner_id;

-- A repository's buckets kept under its name move to its key, added to
-- any already there.
INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported, assumed)
SELECT 'repo', m.k, b.tier, b.bucket, sum(b.reported), sum(b.assumed)
FROM usage_buckets b JOIN repo_budget_keys m ON lower(b.level_key) = m.name
WHERE b.level_kind = 'repo'
GROUP BY m.k, b.tier, b.bucket
ON CONFLICT (level_kind, lower(level_key), tier, bucket) DO UPDATE SET
    reported = usage_buckets.reported + EXCLUDED.reported, assumed = usage_buckets.assumed + EXCLUDED.assumed;

DELETE FROM usage_buckets b USING repo_budget_keys m
WHERE b.level_kind = 'repo' AND lower(b.level_key) = m.name;
