-- Each repository's "next to merge" slot (#5116, #5117, web/freshbase.go):
-- among approved pull requests behind their base branch, the one brought up
-- to date now, so the others' catch-ups aren't wasted when it merges. One
-- row per repository (repo_key, lower case), so every server copy and a
-- restart see the same holder.
--   - pr, head: the pull request holding the slot and its head when it took
--     it; taken_at: when it took it.
--   - progress_at: its last progress (an event about it), at least
--     taken_at: with none for web.freshPassFor the slot moves on.
-- A repository with no holder has no row (store.DB.TakeNextToMerge works
-- the slot out under the repository's lock).
CREATE TABLE IF NOT EXISTS next_to_merge (
    repo_key    text        PRIMARY KEY,
    pr          integer     NOT NULL,
    head        text        NOT NULL DEFAULT '',
    taken_at    timestamptz NOT NULL,
    progress_at timestamptz NOT NULL
);
