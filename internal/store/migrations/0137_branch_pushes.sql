-- Pushes to branches other than the default one (#4220), from the git
-- host's push webhook: the branch and when the last push to it came. A
-- task's suggested branch that has a push from before its claim and no
-- open pull request is a run's leftover, so the next run is told
-- <branch>-2 (then -3, …) and its push isn't refused, without asking the
-- git host. A deleted branch's row goes; rows older than 90 days go when
-- the repository's next push is saved, so the table stays small.
CREATE TABLE IF NOT EXISTS branch_pushes (
    repo      text        NOT NULL, -- lower-case owner/name
    branch    text        NOT NULL,
    pushed_at timestamptz NOT NULL,
    PRIMARY KEY (repo, branch)
);
CREATE INDEX IF NOT EXISTS branch_pushes_pushed ON branch_pushes (repo, pushed_at);
