-- Settings at levels (docs/design/projects/README.md, "Data › Tables"):
-- organizations, projects and their repositories, each level's settings
-- with a version per setting, their history, one counter bumped with every
-- change, the audit log, and the record of the one-time copy from
-- repo_settings. Only adds tables; nothing reads or writes them until the
-- switch (build steps 5 and 6).
--
-- Levels are keyed by the code host's stable IDs, never by names: an
-- organization by (host, owner_id), a repository by (host, repo_id), a
-- project by its own UUIDv7. IDs are text, so any code host's IDs fit.
-- Names are kept next to them for display only.

-- An organization (or a person's account) on a code host.
CREATE TABLE IF NOT EXISTS orgs (
    host           text NOT NULL,
    owner_id       text NOT NULL,
    owner_login    text NOT NULL DEFAULT '',
    kind           text NOT NULL DEFAULT 'organization' CHECK (kind IN ('organization', 'account')),
    installed      boolean NOT NULL DEFAULT true,
    uninstalled_at timestamptz,
    PRIMARY KEY (host, owner_id)
);

-- A group of repositories in one organization.
CREATE TABLE IF NOT EXISTS projects (
    id            uuid PRIMARY KEY,                -- UUIDv7, made by Mergepace
    host          text NOT NULL,
    owner_id      text NOT NULL,
    name          text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    made_by_id    text NOT NULL DEFAULT '',        -- the account ID on the code host
    made_by_login text NOT NULL DEFAULT '',
    made_at       timestamptz NOT NULL DEFAULT now()
);
-- Names are unique per organization, whatever their letter case.
CREATE UNIQUE INDEX IF NOT EXISTS projects_name ON projects (host, owner_id, lower(name));

-- Which project a repository is in. The repository is the key, so it is in
-- at most one project.
CREATE TABLE IF NOT EXISTS project_repos (
    host       text NOT NULL,
    repo_id    text NOT NULL,
    project_id uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    repo_name  text NOT NULL DEFAULT '',           -- owner/name, for display
    PRIMARY KEY (host, repo_id)
);
CREATE INDEX IF NOT EXISTS project_repos_project ON project_repos (project_id);

-- One setting at one level. value NULL means not set (the level follows the
-- one above); the row stays so its version keeps counting. Only settings
-- from internal/levels are written here: never a secret.
CREATE TABLE IF NOT EXISTS level_settings (
    level_kind       text NOT NULL CHECK (level_kind IN ('org', 'project', 'repo')),
    level_key        text NOT NULL,
    setting          text NOT NULL,
    value            jsonb,
    lock             text NOT NULL DEFAULT 'open' CHECK (lock IN ('open', 'locked', 'stricter')),
    version          bigint NOT NULL CHECK (version > 0),
    updated_by_id    text NOT NULL DEFAULT '',
    updated_by_login text NOT NULL DEFAULT '',
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (level_kind, level_key, setting)
);

-- What a setting at a level was before each change (version is the one the
-- change made). The last 20 per setting and level are kept.
CREATE TABLE IF NOT EXISTS level_settings_history (
    level_kind   text NOT NULL,
    level_key    text NOT NULL,
    setting      text NOT NULL,
    version      bigint NOT NULL,
    value_before jsonb,
    lock_before  text NOT NULL DEFAULT 'open',
    by_id        text NOT NULL DEFAULT '',
    by_login     text NOT NULL DEFAULT '',
    at           timestamptz NOT NULL DEFAULT now(),
    summary      text NOT NULL DEFAULT '',
    PRIMARY KEY (level_kind, level_key, setting, version)
);

-- One counter, bumped with every change at any level, so server copies
-- know when to drop their cached settings.
CREATE TABLE IF NOT EXISTS settings_version (
    one     boolean PRIMARY KEY DEFAULT true CHECK (one),
    version bigint NOT NULL DEFAULT 0
);
INSERT INTO settings_version (one, version) VALUES (true, 0) ON CONFLICT DO NOTHING;

-- Who did what, at which level. Kept 400 days (DeleteOldAudit). Never a
-- secret: launcher secrets show as "changed".
CREATE TABLE IF NOT EXISTS audit (
    id         bigserial PRIMARY KEY,
    at         timestamptz NOT NULL DEFAULT now(),
    by_id      text NOT NULL DEFAULT '',           -- the account ID, or '' for "server" and "code host"
    by_login   text NOT NULL DEFAULT '',           -- the login, "server" or "code host"
    level_kind text NOT NULL DEFAULT '',
    level_key  text NOT NULL DEFAULT '',
    level_name text NOT NULL DEFAULT '',
    what       text NOT NULL DEFAULT '',           -- the setting, or the action ("project made")
    summary    text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_at ON audit (at);
CREATE INDEX IF NOT EXISTS audit_level ON audit (level_kind, level_key, at);

-- The one-time copy of repo_settings into level_settings: one row once done.
CREATE TABLE IF NOT EXISTS levels_migration (
    one            boolean PRIMARY KEY DEFAULT true CHECK (one),
    done_at        timestamptz NOT NULL,
    rows_copied    integer NOT NULL DEFAULT 0,
    binary_version text NOT NULL DEFAULT ''
);
