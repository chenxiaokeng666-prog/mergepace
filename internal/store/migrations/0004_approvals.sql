-- Reviewer agents' approvals made through Mergepace (agent session, commit).
CREATE TABLE IF NOT EXISTS approvals (
    repo  text NOT NULL,          -- lower case
    pr    integer NOT NULL,
    sha   text NOT NULL,
    agent text NOT NULL,
    at    timestamptz NOT NULL,
    PRIMARY KEY (repo, pr, sha, agent)
);
-- Who claimed in a repository. Built without CONCURRENTLY (migrations run in
-- a transaction): it blocks event writes briefly while it builds, fine at
-- today's table size.
CREATE INDEX IF NOT EXISTS events_claims ON events (lower(repo), lower(btrim(agent))) WHERE kind = 'claim_granted';
