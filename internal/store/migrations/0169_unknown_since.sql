-- Since when each open pull request's review state has been "not known"
-- at its head (#5925): its merge decision isn't kept yet, as while its
-- merge rules check is queued or running. The agent plan counts one
-- unknown for more than 10 minutes, with passing tests, as waiting for a
-- review, and repo_status shows one it can't count as stuck. A row is
-- deleted once the pull request is known, closes or leaves the plan's
-- list, and starts again when its head changes (NoteUnknown). Repositories
-- are lower case. At most 200 rows per repository.
CREATE TABLE IF NOT EXISTS unknown_since (
    repo  text NOT NULL,
    pr    integer NOT NULL,
    head  text NOT NULL,
    since timestamptz NOT NULL,
    PRIMARY KEY (repo, pr)
);
