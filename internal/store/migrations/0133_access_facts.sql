-- Answers about access read from the code host (#4009): whether the merge
-- rules check is required on a repository's default branch, a person's
-- permission on a repository, and who can approve there. Saved with when
-- they were read, so a restart, a deploy or another server copy doesn't
-- read them again while they are younger than the backstop (AGENTS.md
-- "Save, don't recompute"). kind is "require", "perm", "approvers" or
-- "seen" (when the events that drop them last arrived from an owner); key
-- tells answers of one kind and repository apart ("" when there's one).
CREATE TABLE IF NOT EXISTS access_facts (
    kind     text        NOT NULL,
    repo_key text        NOT NULL,
    key      text        NOT NULL,
    value    text        NOT NULL,
    read_at  timestamptz NOT NULL,
    PRIMARY KEY (kind, repo_key, key)
);

CREATE INDEX IF NOT EXISTS access_facts_read_at ON access_facts (read_at);

-- When a webhook last dropped one kind of answer for a repository
-- ("owner/name") or for every repository of an owner ("owner/"): an
-- answer read before then is never saved after it, so a read that raced
-- the webhook can't bring the old answer back.
CREATE TABLE IF NOT EXISTS access_fact_drops (
    kind       text        NOT NULL,
    scope      text        NOT NULL,
    dropped_at timestamptz NOT NULL,
    PRIMARY KEY (kind, scope)
);

CREATE INDEX IF NOT EXISTS access_fact_drops_dropped_at ON access_fact_drops (dropped_at);
