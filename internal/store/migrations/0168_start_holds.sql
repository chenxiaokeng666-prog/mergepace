-- Tasks held for builder starts on their way (#5876, #5898): when the
-- dispatcher saves a builder start for new work, the first free task of
-- its tier is held for it (start_id) until its first next_task or until
-- held_until (the start's call-in window), so no other agent takes it in
-- between. One live hold per start and per task (SaveStartHold, under a
-- per-repository lock); rows past held_until are deleted on the next save.
-- Repositories are lower case, starts lower case, tasks refs ("#12"). At
-- most 1,000 rows per repository, the oldest first out.
CREATE TABLE IF NOT EXISTS start_holds (
    repo       text NOT NULL,
    start_id   text NOT NULL,
    task       text NOT NULL,
    held_until timestamptz NOT NULL,
    held_at    timestamptz NOT NULL,
    PRIMARY KEY (repo, start_id)
);
CREATE INDEX IF NOT EXISTS start_holds_task ON start_holds (repo, task);
