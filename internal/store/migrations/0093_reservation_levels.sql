-- The levels each usage reservation counts against, by key (#2825): the
-- organization's level key (host:owner_id), the project's ID and the
-- repository's level key (host:repo_id). A shared budget matches open
-- reservations by these keys, not by the repository's name, so a
-- repository or organization renamed while a reservation is open keeps
-- counting it. A project's budget matches through the repository's key and
-- the project's repositories now, so a repository that moves between
-- projects takes its open reservations with it (docs/design/usage, "Buckets
-- only where a budget is"). '' is a key not known: that level matches the
-- reservation by name, as before.
ALTER TABLE usage_reservations ADD COLUMN IF NOT EXISTS org_key text NOT NULL DEFAULT '';
ALTER TABLE usage_reservations ADD COLUMN IF NOT EXISTS project_key text NOT NULL DEFAULT '';
ALTER TABLE usage_reservations ADD COLUMN IF NOT EXISTS repo_key text NOT NULL DEFAULT '';

-- Reservations open now get their keys from today's names, each only when
-- exactly one key matches (else it stays '' and is matched by name). The
-- repository's: its settings row, else its project row.
UPDATE usage_reservations r SET repo_key = coalesce((SELECT min(k) FROM (
        SELECT host || ':' || repo_id AS k FROM repo_settings
            WHERE lower(repo) = lower(r.repo) AND host <> '' AND repo_id NOT IN ('', '-')
        UNION SELECT host || ':' || repo_id FROM project_repos
            WHERE lower(repo_name) = lower(r.repo) AND repo_name <> ''
    ) n HAVING count(*) = 1), '')
WHERE r.released_at IS NULL AND r.repo_key = '';

-- The project the repository is in.
UPDATE usage_reservations r SET project_key = coalesce((SELECT p.project_id::text FROM project_repos p
        WHERE p.host || ':' || p.repo_id = r.repo_key), '')
WHERE r.released_at IS NULL AND r.project_key = '' AND r.repo_key <> '';

-- The organization: its project's, else the one organization with the
-- repository owner's login.
UPDATE usage_reservations r SET org_key = coalesce(
        (SELECT p.host || ':' || p.owner_id FROM projects p WHERE p.id::text = r.project_key),
        (SELECT min(k) FROM (SELECT DISTINCT host || ':' || owner_id AS k FROM orgs
            WHERE lower(owner_login) = lower(split_part(r.repo, '/', 1)) AND owner_login <> '') o HAVING count(*) = 1),
        '')
WHERE r.released_at IS NULL AND r.org_key = '';
