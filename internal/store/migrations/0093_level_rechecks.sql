-- Rechecks after a settings change (docs/design/projects/README.md, "After
-- a change: recheck open pull requests"): every save that can change merge
-- decisions queues its scope here, in the same transaction, so the open
-- pull requests are checked again even if the server copy that saved it
-- stops halfway or restarts. A project's change is queued as its
-- repositories, so a deleted project's repositories are still rechecked.
-- One row per organization or repository; a newer change raises version.
CREATE TABLE IF NOT EXISTS level_rechecks (
    level_kind  text NOT NULL CHECK (level_kind IN ('org', 'repo')),
    level_key   text NOT NULL,
    name        text NOT NULL DEFAULT '',          -- the organization's login, or the repository's owner/name
    version     bigint NOT NULL,                   -- the settings version after the latest change queued
    queued_at   timestamptz NOT NULL DEFAULT now(),
    taken_until timestamptz,                       -- a copy is doing it until then
    PRIMARY KEY (level_kind, level_key)
);
CREATE INDEX IF NOT EXISTS level_rechecks_queued ON level_rechecks (queued_at);

-- Each "may merge" result the merge rules check posted that is still the
-- latest on its pull request, so the recheck after a change holds every
-- one in scope, whichever server copy posted it and after a restart, and
-- any copy finds one decided on settings older than those in force. Saved
-- before the result is posted; removed when a later result says otherwise,
-- when it is held, or when the pull request is no longer open.
CREATE TABLE IF NOT EXISTS merge_check_yes (
    repo_key  text NOT NULL,                       -- lower-case owner/name
    pr        integer NOT NULL,
    repo      text NOT NULL,                       -- owner/name as posted
    head      text NOT NULL,                       -- the commit it was posted on
    settings  text NOT NULL DEFAULT '',            -- the chain of settings versions it was decided on ('' without levels)
    posted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (repo_key, pr)
);
