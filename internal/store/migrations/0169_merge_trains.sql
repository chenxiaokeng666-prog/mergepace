-- Mergepace's own merge trains (#5870; docs/design/launch, "Merge train
-- when the code host has no queue"): each train's number, branch, the base
-- branch's head it was made from, the commit its CI tests, and its pull
-- requests with their exact heads and the train's head right after each,
-- so a restart or another server copy lands or ends it without building it
-- again. At most one running train per repository (ended_at null); a
-- repository keeps its newest 50 ended trains, for their numbers.
CREATE TABLE IF NOT EXISTS merge_trains (
    repo        text        NOT NULL, -- lower-case owner/name
    number      integer     NOT NULL,
    state       text        NOT NULL, -- building, testing, landing
    branch      text        NOT NULL DEFAULT '',
    base_branch text        NOT NULL DEFAULT '',
    base        text        NOT NULL DEFAULT '', -- the base branch's head it was made from
    head        text        NOT NULL DEFAULT '', -- the train branch's head: what CI tests
    pulls       jsonb       NOT NULL DEFAULT '[]', -- [{pr, head, after}] in train order
    started_at  timestamptz NOT NULL,
    updated_at  timestamptz NOT NULL,
    ended_at    timestamptz,
    ended_why   text        NOT NULL DEFAULT '',
    PRIMARY KEY (repo, number)
);
CREATE UNIQUE INDEX IF NOT EXISTS merge_trains_running ON merge_trains (repo) WHERE ended_at IS NULL;
