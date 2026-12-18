-- The one-time copy of repo_settings into level_settings
-- (docs/design/projects/README.md, "Moving today's settings across"; #207):
-- each repository's progress, so the copy survives restarts. A repository
-- the code host can't read is tried again at each start; after 10 failed
-- tries it is given up (given_up_at, with an audit entry) and its
-- repo_settings row is kept as it is. A copied one (copied_at) is never
-- copied again, so a later copy can't write over changes made at levels
-- since. Kept apart from repo_settings, which people edit.
CREATE TABLE IF NOT EXISTS levels_copy_tries (
    repo        text PRIMARY KEY,                -- lower-case owner/name, as repo_settings keys it
    host        text NOT NULL DEFAULT '',        -- the code host and repository ID it was copied to
    repo_id     text NOT NULL DEFAULT '',
    tries       integer NOT NULL DEFAULT 0 CHECK (tries >= 0),
    last_error  text NOT NULL DEFAULT '',        -- why the last try failed, in words; never a secret
    copied_at   timestamptz,
    given_up_at timestamptz,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- One saved row per repository level: a stale row from before a rename
-- (another name, the same repository) is never copied on top of the one in
-- force.
CREATE UNIQUE INDEX IF NOT EXISTS levels_copy_tries_one_per_repo
    ON levels_copy_tries (host, repo_id) WHERE copied_at IS NOT NULL;
