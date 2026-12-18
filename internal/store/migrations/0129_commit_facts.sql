-- Answers about a commit the code host gave (#3509): who wrote and
-- committed a commit, whether its tree has a .gitmodules, a pull request's
-- file list at a head and its changes between a head and a base commit.
-- Saved behind the code host client's memory, so a restart, a deploy or
-- another server copy doesn't ask again (AGENTS.md "Save, don't
-- recompute"). A row is keyed by the API address, the repository in lower
-- case, the kind of answer and the commits it is about (full SHAs only);
-- body is the answer as JSON, saved when it was read, used when it was
-- last read back. Rows unused for a while go, and the table stays within
-- its bounds, least recently used first. The key starts with repo, so
-- "Delete this organization's data" finds an organization's rows from it.
CREATE TABLE IF NOT EXISTS commit_facts (
    api   text        NOT NULL,
    repo  text        NOT NULL,
    kind  text        NOT NULL,
    key   text        NOT NULL,
    body  bytea       NOT NULL,
    size  integer     NOT NULL,
    saved timestamptz NOT NULL,
    used  timestamptz NOT NULL,
    PRIMARY KEY (repo, api, kind, key)
);

CREATE INDEX IF NOT EXISTS commit_facts_used ON commit_facts (used);
