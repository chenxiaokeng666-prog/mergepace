-- A repository's rows in level_settings name its owner's ID and its
-- owner/name (#216), so a lock at an organization lists every repository
-- below it that sets its own value, by a database read: the key
-- (host:repo_id) names neither. Filled on each save; '' when not known.
-- Named *_levels.sql, as the migrations of level_settings are.
ALTER TABLE level_settings ADD COLUMN IF NOT EXISTS owner_id text NOT NULL DEFAULT '';
ALTER TABLE level_settings ADD COLUMN IF NOT EXISTS repo_name text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS level_settings_repo_owner ON level_settings (owner_id, setting)
    WHERE level_kind = 'repo' AND owner_id <> '';

-- Rows saved before: from the repository's project, else from the one-time
-- copy's row and its owner's login (orgs).
UPDATE level_settings l SET owner_id = p.owner_id, repo_name = CASE WHEN l.repo_name = '' THEN r.repo_name ELSE l.repo_name END
FROM project_repos r JOIN projects p ON p.id = r.project_id
WHERE l.level_kind = 'repo' AND l.owner_id = '' AND l.level_key = r.host || ':' || r.repo_id;

UPDATE level_settings l SET owner_id = o.owner_id, repo_name = CASE WHEN l.repo_name = '' THEN t.repo ELSE l.repo_name END
FROM levels_copy_tries t, orgs o
WHERE l.level_kind = 'repo' AND l.owner_id = '' AND t.repo_id <> '' AND l.level_key = t.host || ':' || t.repo_id
    AND o.host = t.host AND o.owner_login <> '' AND lower(o.owner_login) = lower(split_part(t.repo, '/', 1))
    AND (SELECT count(*) FROM orgs o2 WHERE o2.host = t.host AND lower(o2.owner_login) = lower(split_part(t.repo, '/', 1))) = 1;
