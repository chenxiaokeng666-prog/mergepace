-- "Undo after main breaks" (#5307; docs/design/trust, section 2): the
-- merges Mergepace reverted by itself because main's tests failed on them
-- (merge.auto_revert). One row per repository and merge commit, so a
-- restart, a second server copy or a repeated webhook never opens a second
-- revert. repo_key is the repository's key as stored keys use it
-- (store.RepoKey: host:repo_id), so a rename keeps its rows; merge_commit
-- is the failing commit (lower case, as main_red records it); pr is the
-- merge undone; revert is the pull request that reverts it, 0 while it is
-- being opened or when the code host didn't open it (never tried again);
-- at is when the row was taken. A row is only written for a merge that
-- broke main, so a repository holds few.
CREATE TABLE IF NOT EXISTS auto_reverts (
    repo_key     text        NOT NULL,
    merge_commit text        NOT NULL,
    pr           integer     NOT NULL,
    revert       integer     NOT NULL DEFAULT 0,
    at           timestamptz NOT NULL,
    PRIMARY KEY (repo_key, merge_commit)
);
