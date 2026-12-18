-- The deploy fact (#860; launch design, "A ready-made team", part 3,
-- "Deploy fact"): whether a repository's default branch's newest commit is
-- deployed, as last read from the code host. Kept here so it survives a
-- restart and every server copy shows the same; pages read this row, never
-- the code host. One row per repository.
CREATE TABLE IF NOT EXISTS deploy_facts (
    repo          text PRIMARY KEY,                 -- lower-case owner/name
    name          text NOT NULL,                    -- owner/name as last read
    branch        text NOT NULL DEFAULT '',
    commit_sha    text NOT NULL DEFAULT '',         -- the default branch's newest commit
    workflow      text NOT NULL DEFAULT '',         -- deploy.workflow at that commit ('' for deployments)
    first_seen    timestamptz,                      -- when that commit was first read as the newest
    ci_passed     timestamptz,                      -- when its CI passed; NULL: not yet
    deployed      boolean NOT NULL DEFAULT false,
    deployed_at   timestamptz,
    environment   text NOT NULL DEFAULT '',
    url           text NOT NULL DEFAULT '',         -- the environment's address, '' when not given
    last_deploy   timestamptz,                      -- the newest deploy of the branch seen (any commit)
    checked       timestamptz,                      -- when the code host was last read
    alerted       boolean NOT NULL DEFAULT false,   -- deploy_missing given for that commit
    updated_at    timestamptz NOT NULL DEFAULT now()
);
