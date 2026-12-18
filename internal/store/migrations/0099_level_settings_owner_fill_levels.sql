-- A repository's rows in level_settings saved before #3020 by Save or
-- SaveAsServer, for a repository in no project, still note no owner
-- (0096 filled only those it could place then), so a lock at their
-- organization doesn't list them (LevelsBelow, #3030). Filled once here
-- from what Mergepace already knows of the repository, by its key
-- (host:repo_id): the owner its other rows note, its project's owner, and
-- the owner's login in its names (its saved settings, its one-time copy,
-- its rows' own name, where a rename or transfer put it) matched to one
-- organization. Only when everything known names the same owner: a row
-- with no match, or with more than one owner, stays as it is. Only
-- owner_id, and repo_name where empty, change. Named *_levels.sql, as the
-- migrations of level_settings are.

CREATE TEMPORARY TABLE level_owner_keys ON COMMIT DROP AS
SELECT k.level_key, k.repo_id, left(k.level_key, length(k.level_key) - length(k.repo_id) - 1) AS host
FROM (SELECT DISTINCT level_key, substring(level_key FROM '[^:]*$') AS repo_id FROM level_settings
    WHERE level_kind = 'repo' AND owner_id = '' AND level_key LIKE '_%:_%') k;

-- The names known for each key, best first: its rows' own, its project
-- row's and its saved settings' (both follow renames), its one-time copy's, and where a rename
-- or transfer put it (an owner only).
CREATE TEMPORARY TABLE level_owner_names ON COMMIT DROP AS
SELECT k.level_key, k.host, n.name, n.best FROM level_owner_keys k JOIN LATERAL (
    SELECT DISTINCT l.repo_name AS name, 1 AS best FROM level_settings l
        WHERE l.level_kind = 'repo' AND l.level_key = k.level_key AND l.repo_name <> ''
    UNION ALL SELECT r.repo_name, 2 FROM project_repos r WHERE r.host = k.host AND r.repo_id = k.repo_id
    UNION ALL SELECT s.repo, 3 FROM repo_settings s WHERE s.host = k.host AND s.repo_id = k.repo_id
    UNION ALL SELECT t.repo, 4 FROM levels_copy_tries t WHERE t.host = k.host AND t.repo_id = k.repo_id
    UNION ALL SELECT m.owner || '/', 5 FROM moved_repos m WHERE m.host = k.host AND m.repo_id = k.repo_id
) n ON split_part(n.name, '/', 1) <> '';

CREATE TEMPORARY TABLE level_owner_found ON COMMIT DROP AS
SELECT level_key, min(owner_id) AS owner_id FROM (
    SELECT k.level_key, l.owner_id FROM level_owner_keys k JOIN level_settings l
        ON l.level_kind = 'repo' AND l.level_key = k.level_key AND l.owner_id <> ''
    UNION ALL SELECT k.level_key, p.owner_id FROM level_owner_keys k
        JOIN project_repos r ON r.host = k.host AND r.repo_id = k.repo_id JOIN projects p ON p.id = r.project_id
    UNION ALL SELECT n.level_key, o.owner_id FROM level_owner_names n JOIN orgs o
        ON o.host = n.host AND o.owner_login <> '' AND lower(o.owner_login) = lower(split_part(n.name, '/', 1))
) c
GROUP BY level_key HAVING count(DISTINCT owner_id) = 1;

UPDATE level_settings l SET owner_id = f.owner_id, repo_name = CASE WHEN l.repo_name <> '' THEN l.repo_name ELSE coalesce((
        SELECT n.name FROM level_owner_names n JOIN orgs o ON o.host = n.host AND o.owner_id = f.owner_id
        WHERE n.level_key = f.level_key AND split_part(n.name, '/', 2) <> '' AND lower(o.owner_login) = lower(split_part(n.name, '/', 1))
        ORDER BY n.best, n.name LIMIT 1), '') END
FROM level_owner_found f
WHERE l.level_kind = 'repo' AND l.owner_id = '' AND l.level_key = f.level_key;
