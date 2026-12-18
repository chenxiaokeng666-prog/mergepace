-- The launcher an event is about (#2041): its ID on a launcher's events
-- (launcher_broken, launcher_fixed and the others recorded with the
-- launcher), so the Agents page and notifications find it without parsing
-- the event's text. '' on other kinds and on events saved before it was
-- kept.
ALTER TABLE events ADD COLUMN IF NOT EXISTS launcher_id text NOT NULL DEFAULT '';
