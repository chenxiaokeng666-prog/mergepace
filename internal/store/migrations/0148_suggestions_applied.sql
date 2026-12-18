-- Auto suggestions (stats design, "Suggestions that act", kind 2; #4933).
--
-- suggestion_ticks: for each auto suggestion whose condition holds at a
-- repository, since when it has held on the stats worker's ticks in a row
-- and the last tick it held on, so the two-ticks rule survives a restart
-- and holds across server copies. A tick on which it doesn't hold drops
-- its row.
CREATE TABLE IF NOT EXISTS suggestion_ticks (
    repo       text        NOT NULL, -- lower-case owner/name
    rule       text        NOT NULL, -- file_clash, waits_on_task
    target     text        NOT NULL, -- the file or the task it adds
    held_since timestamptz NOT NULL,
    last_seen  timestamptz NOT NULL,
    PRIMARY KEY (repo, rule, target)
);

-- suggestions_applied: each change Mergepace made for an auto suggestion,
-- one per repository, rule and target, so two server copies never make it
-- twice. A copy claims the row (claimed_at) before it saves the setting
-- and fills in the rest once the save worked; a claim left unfinished
-- (the copy stopped) can be taken again after a while. value_before is
-- the repository's own value before (NULL: none set), for Undo.
CREATE TABLE IF NOT EXISTS suggestions_applied (
    id           bigserial   PRIMARY KEY,
    repo         text        NOT NULL, -- lower-case owner/name
    rule         text        NOT NULL,
    target       text        NOT NULL,
    setting      text        NOT NULL, -- routing.one_at_a_time, routing.first
    value_before jsonb,
    value_after  jsonb,
    changed      boolean     NOT NULL DEFAULT false, -- false: it was in force already
    claimed_at   timestamptz NOT NULL,
    applied_at   timestamptz,
    undo_until   timestamptz,
    UNIQUE (repo, rule, target)
);
