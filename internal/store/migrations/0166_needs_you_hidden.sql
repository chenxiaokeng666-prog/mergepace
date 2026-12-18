-- Needs you items a person hid (#5656): one row per hidden item of a
-- repository, so the row doesn't come back for the same thing after a
-- restart or on another server copy. repo the repository (lower case);
-- kind which Needs you row (risky_new: patterns of today's default
-- risky-files list that a saved copy lacks, answered "Not these"); key
-- what was hidden (for risky_new, one pattern); by_login who hid it; at
-- when. Generic on purpose, so other Needs you rows can reuse it. Capped
-- per repository and kind (store.NeedsYouHiddenMax): past it the oldest
-- go. Nothing here is a secret, so nothing is sealed.
CREATE TABLE IF NOT EXISTS needs_you_hidden (
    repo     text        NOT NULL,
    kind     text        NOT NULL,
    key      text        NOT NULL,
    by_login text        NOT NULL DEFAULT '',
    at       timestamptz NOT NULL,
    PRIMARY KEY (repo, kind, key)
);
CREATE INDEX IF NOT EXISTS needs_you_hidden_at ON needs_you_hidden (repo, kind, at DESC, key);
