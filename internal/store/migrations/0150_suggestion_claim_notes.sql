-- Suggestions that apply (#4987, after #4933).
--
-- noted: a copy that claimed a change notes the values it is about to save
-- (value_before, value_after) before it saves the setting. When it stops
-- before finishing (or its finish fails), the copy that takes the claim
-- over finds the change in force and finishes it with those values, so the
-- value Undo needs is never lost.
ALTER TABLE suggestions_applied ADD COLUMN IF NOT EXISTS noted boolean NOT NULL DEFAULT false;

-- suggestion_first_seen: a repository's routing.first as Mergepace last
-- saw it, and the latest time a task was taken off it by anything other
-- than Mergepace's own change (removed_at; NULL: none seen). routing.first
-- keeps no history, so this is how a task a person took off by hand
-- counts as a change by hand. ours: the tasks of it Mergepace itself
-- handed out first (each with its end), which aren't by hand. One row per
-- repository.
CREATE TABLE IF NOT EXISTS suggestion_first_seen (
    repo       text        PRIMARY KEY, -- lower-case owner/name
    tasks      jsonb       NOT NULL,    -- [{"ref": "#12", "until": "…"}]
    ours       jsonb       NOT NULL DEFAULT '[]',
    seen_at    timestamptz NOT NULL,
    removed_at timestamptz
);
