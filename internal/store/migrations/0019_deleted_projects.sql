-- Deleted projects, kept 30 days for "Undo the delete"
-- (docs/design/projects/README.md, "Deleting a project can be undone for 30
-- days"): the project's name, who made it, its organization and its list of
-- repositories. Its settings and locks are kept in level_settings_history.
-- After 30 days DeleteOldProjects removes the project, its repository list
-- and its history rows, with an audit entry. Only adds tables.

CREATE TABLE IF NOT EXISTS deleted_projects (
    id               uuid PRIMARY KEY,             -- the project's own ID, kept
    host             text NOT NULL,
    owner_id         text NOT NULL,
    name             text NOT NULL,
    made_by_id       text NOT NULL DEFAULT '',
    made_by_login    text NOT NULL DEFAULT '',
    made_at          timestamptz NOT NULL,
    deleted_by_id    text NOT NULL DEFAULT '',
    deleted_by_login text NOT NULL DEFAULT '',
    deleted_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS deleted_projects_org ON deleted_projects (host, owner_id, deleted_at);
CREATE INDEX IF NOT EXISTS deleted_projects_at ON deleted_projects (deleted_at);

-- The repositories a deleted project had when it was deleted. A repository
-- can be in several deleted projects (and in a live one).
CREATE TABLE IF NOT EXISTS deleted_project_repos (
    project_id uuid NOT NULL REFERENCES deleted_projects (id) ON DELETE CASCADE,
    host       text NOT NULL,
    repo_id    text NOT NULL,
    repo_name  text NOT NULL DEFAULT '',
    PRIMARY KEY (project_id, host, repo_id)
);
