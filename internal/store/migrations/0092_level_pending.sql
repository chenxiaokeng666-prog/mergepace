-- Stricter settings saved in a repository's saved row (repo_settings) that
-- its level hasn't got yet (#2837): a stricter mode a person picked while
-- the repository couldn't be read, or Mergepace's Watch only and Small
-- preset for a new repository while its settings were being moved. Kept
-- here, not only in one server copy's memory, so a restart or another copy
-- still brings them to the level before any decision reads it (nothing
-- gets looser silently). A row is removed once its level has the values.
CREATE SEQUENCE IF NOT EXISTS level_pending_seq;

CREATE TABLE IF NOT EXISTS level_pending (
    repo          text PRIMARY KEY,                 -- lower-case owner/name, as repo_settings keys it
    mode          text NOT NULL DEFAULT '',         -- the stricter mode, or '' when the mode isn't waiting
    agents        boolean NOT NULL DEFAULT false,   -- agents at the same time is waiting
    agents_fewest integer NOT NULL DEFAULT 0 CHECK (agents_fewest >= 0),
    agents_most   integer NOT NULL DEFAULT 0 CHECK (agents_most >= 0),
    by_id         text NOT NULL DEFAULT '',         -- who saved it, as the level's audit records them
    by_login      text NOT NULL DEFAULT '',
    seq           bigint NOT NULL DEFAULT 0,        -- new with every change, so a removal never takes a newer one
    updated_at    timestamptz NOT NULL DEFAULT now()
);
