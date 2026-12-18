-- The Setup page's latest rows per repository (#1200), so every server copy
-- shows the same ones: one copy at a time checks the repositories
-- (store.RunAlone) and saves each result here; a "Check again" on any copy
-- saves its result too. One row per repository (any case); rows of
-- repositories Mergepace is no longer installed on are dropped by the
-- checking copy.
CREATE TABLE IF NOT EXISTS setup_results (
    repo    text NOT NULL,
    rows    jsonb NOT NULL,
    checked timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS setup_results_repo ON setup_results (lower(repo));
