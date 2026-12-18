-- Merge train marks (#6452): what Mergepace knows of each pull request for
-- its merge trains, saved so every server copy sees the same ready pull
-- requests and a restart keeps them (before, each copy kept its own in
-- memory, so two ready pull requests rarely met on one copy and no train
-- formed). One row per pull request, on one head:
--   held      the fresh-base hold's title on head ('' when none): only a
--             pull request held by it may join a train;
--   ready_at  when it joined, on head (null: it hasn't, or a train it was
--             in ended and it joins again with its next check);
--   left_out  a train left it out, or failed with it, on head: it merges
--             on its own and doesn't join again on that head.
-- A repository keeps its newest 500 rows; rows untouched for 30 days are
-- dropped on the next save.
CREATE TABLE IF NOT EXISTS train_marks (
    repo       text        NOT NULL, -- lower-case owner/name
    pr         integer     NOT NULL,
    head       text        NOT NULL,
    held       text        NOT NULL DEFAULT '',
    ready_at   timestamptz,
    left_out   boolean     NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (repo, pr)
);
CREATE INDEX IF NOT EXISTS train_marks_updated ON train_marks (repo, updated_at DESC);
