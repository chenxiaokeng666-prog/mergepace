-- "Pause here" (#221, #4421; docs/design/projects/README.md, "Screens":
-- an inherited launcher shows "From project Mobile app" with "Pause
-- here"): one repository pauses a launcher set at its organization or its
-- project for itself only. repo_key is the repository's key as stored
-- keys use it (store.RepoKey: host:repo_id); paused_by and paused_at say
-- who paused it and when. Removing the launcher (or its organization's
-- data, which removes its launchers) removes its rows. At most one row per
-- repository and launcher, so a repository has no more rows than the
-- launchers at its levels.
CREATE TABLE IF NOT EXISTS launcher_paused_here (
    repo_key    text NOT NULL,
    launcher_id text NOT NULL REFERENCES launchers (id) ON DELETE CASCADE,
    paused_by   text NOT NULL DEFAULT '',
    paused_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (repo_key, launcher_id)
);
-- The cascade from launchers finds a launcher's rows by its ID.
CREATE INDEX IF NOT EXISTS launcher_paused_here_launcher ON launcher_paused_here (launcher_id);
