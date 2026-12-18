-- mergepace: no transaction
-- A launcher at an organization or a project shares its hourly limit, its
-- broken state and its starts with every repository using it (#220), so
-- the dispatcher reads its recent starts in every repository by its ID
-- (store.DB.SharedStarts).
CREATE INDEX CONCURRENTLY IF NOT EXISTS launcher_starts_launcher_at ON launcher_starts (launcher_id, at DESC);
