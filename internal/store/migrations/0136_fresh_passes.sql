-- The fresh-base rule's passes and holds (#3807, web/freshbase.go): one row
-- per repository (repo_key, lower case) and pull request, so every server
-- copy and a restart see the same ones.
--   - A pass: the rule let the pull request through at passed_at, changing
--     dirs (all_dirs: every folder). While it hasn't merged, for
--     web.freshPassFor, another pull request in one of its folders waits
--     (store.DB.TakeFreshPass takes passes under the repository's lock).
--     passed_at is null when the row holds no pass.
--   - A hold or a note on head: held with the check's title, why and needs
--     (moved: the base branch moved under it), since held_since; or only a
--     note that the rule let head through (not held), so no copy reads what
--     changed on the base branch again for it.
-- noted_at is the row's last write: rows older than a day are deleted on
-- the next write, and each repository keeps at most
-- store.MaxFreshPerRepo rows.
CREATE TABLE IF NOT EXISTS fresh_passes (
    repo_key   text        NOT NULL,
    pr         integer     NOT NULL,
    passed_at  timestamptz,
    dirs       text[]      NOT NULL DEFAULT '{}',
    all_dirs   boolean     NOT NULL DEFAULT false,
    head       text        NOT NULL DEFAULT '',
    held       boolean     NOT NULL DEFAULT false,
    moved      boolean     NOT NULL DEFAULT false,
    title      text        NOT NULL DEFAULT '',
    why        text        NOT NULL DEFAULT '',
    needs      text        NOT NULL DEFAULT '',
    held_since timestamptz,
    noted_at   timestamptz NOT NULL,
    PRIMARY KEY (repo_key, pr)
);

CREATE INDEX IF NOT EXISTS fresh_passes_noted_at ON fresh_passes (noted_at);
