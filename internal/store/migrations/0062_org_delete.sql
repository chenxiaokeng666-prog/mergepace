-- "Delete this organization's data" and deleting it 30 days after the App
-- is uninstalled (#1906; trust design, section 13). One row per
-- organization (or personal account) whose data is being deleted or will
-- be: org is its login in lower case, as org_repos.org and the first part
-- of every repository name. DeleteOrgBatch works through the stages one
-- batch at a time, so a large organization doesn't hold the database; a
-- batch locks its row (FOR UPDATE SKIP LOCKED), so two server copies never
-- work on the same organization at once.
CREATE TABLE IF NOT EXISTS org_deletes (
    org      text PRIMARY KEY CHECK (org <> '' AND org = lower(org)),
    host     text NOT NULL DEFAULT '',
    owner_id text NOT NULL DEFAULT '',
    -- asked: someone pressed the button; uninstalled: the App was removed
    -- from every repository, and due is 30 days later.
    reason   text NOT NULL CHECK (reason IN ('asked', 'uninstalled')),
    by_login text NOT NULL DEFAULT '',
    asked_at timestamptz NOT NULL,
    due      timestamptz NOT NULL,
    started  timestamptz,
    finished timestamptz,
    -- Where it got to: the stage, the keys of the rows that stage deletes
    -- (read again once a batch comes back short), and rows deleted of
    -- about how many there were.
    stage    integer NOT NULL DEFAULT 0,
    keys     text[] NOT NULL DEFAULT '{}',
    -- The level keys of its projects and repositories, read when it
    -- starts (some are found only through launchers, which go first).
    level_keys text[] NOT NULL DEFAULT '{}',
    -- For an uninstall: the repositories the App was removed from, and
    -- when the code host last confirmed it reaches none of them. A
    -- deletion after an uninstall starts only within an hour of that
    -- check, so a reinstall whose delivery was lost still keeps
    -- everything.
    repos    text[] NOT NULL DEFAULT '{}',
    checked  timestamptz,
    done     bigint NOT NULL DEFAULT 0,
    total    bigint NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS org_deletes_due ON org_deletes (due) WHERE finished IS NULL;
