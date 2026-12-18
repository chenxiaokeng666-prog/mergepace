-- What each pull request's merge rules check last posted (#4008), so a
-- restart, a deploy or another server copy doesn't post an unchanged
-- result again (web.checkQueue.last, AGENTS.md "Save, don't recompute").
-- One row per pull request: sig is the posted result's signature (head,
-- status, conclusion, title, settings and holds), status what was posted,
-- ci_since since when it waits for CI on head (null when it doesn't).
-- Rows not posted for postedChecksKeep are deleted when a new one is saved.
CREATE TABLE IF NOT EXISTS posted_checks (
    repo_key  text        NOT NULL,
    pr        integer     NOT NULL,
    head      text        NOT NULL,
    sig       text        NOT NULL,
    status    text        NOT NULL,
    settings  text        NOT NULL DEFAULT '',
    posted_at timestamptz NOT NULL,
    ci_since  timestamptz,
    PRIMARY KEY (repo_key, pr)
);

CREATE INDEX IF NOT EXISTS posted_checks_posted_at ON posted_checks (posted_at);
