-- When an organization or a project was paused (#5711): "Starting agents
-- paused" on at that level pauses every repository below it, but writes no
-- pause event for them, so the pace counted those hours as merge time. Each
-- period is saved here, one row per pause at a level: to_at is NULL while it
-- lasts. The pace leaves the periods of a repository's levels out of its
-- merge time, as it does the repository's own "Pause everything" (#5622).
CREATE TABLE IF NOT EXISTS level_pause_periods (
    level_kind text NOT NULL CHECK (level_kind IN ('org', 'project')),
    level_key  text NOT NULL,
    from_at    timestamptz NOT NULL,
    to_at      timestamptz,
    CHECK (to_at IS NULL OR to_at >= from_at)
);
CREATE INDEX IF NOT EXISTS level_pause_periods_level ON level_pause_periods (level_kind, level_key, from_at);
-- At most one open period per level, so two saves at once never open two.
CREATE UNIQUE INDEX IF NOT EXISTS level_pause_periods_open ON level_pause_periods (level_kind, level_key) WHERE to_at IS NULL;

-- The periods follow the saved setting itself, whatever writes it (a save,
-- "Use the parent value", a project deleted or put back, an organization
-- removed), so no way to change the pause can miss one. Only true pauses:
-- a value that isn't true leaves no period, so merge time is never counted
-- shorter than it was.
CREATE OR REPLACE FUNCTION level_pause_periods_note() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    was boolean := false;
    now_paused boolean := false;
    kind text;
    key text;
BEGIN
    IF TG_OP <> 'INSERT' THEN
        was := OLD.setting = 'starts_paused' AND OLD.level_kind IN ('org', 'project') AND coalesce(OLD.value = 'true'::jsonb, false);
        kind := OLD.level_kind;
        key := OLD.level_key;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        now_paused := NEW.setting = 'starts_paused' AND NEW.level_kind IN ('org', 'project') AND coalesce(NEW.value = 'true'::jsonb, false);
    END IF;
    -- A row moved to another key (an organization's settings moved to its
    -- new ID) ends the old key's period and starts the new key's.
    IF was AND (NOT now_paused OR NEW.level_kind <> kind OR NEW.level_key <> key) THEN
        UPDATE level_pause_periods SET to_at = greatest(now(), from_at)
            WHERE level_kind = kind AND level_key = key AND to_at IS NULL;
    END IF;
    IF now_paused AND NOT (was AND NEW.level_kind = kind AND NEW.level_key = key) THEN
        INSERT INTO level_pause_periods (level_kind, level_key, from_at)
            VALUES (NEW.level_kind, NEW.level_key, now()) ON CONFLICT DO NOTHING;
    END IF;
    RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER level_pause_periods_note AFTER INSERT OR UPDATE OR DELETE ON level_settings
    FOR EACH ROW EXECUTE FUNCTION level_pause_periods_note();

-- A level paused today: its period starts when the pause was saved.
INSERT INTO level_pause_periods (level_kind, level_key, from_at)
    SELECT level_kind, level_key, updated_at FROM level_settings
    WHERE setting = 'starts_paused' AND level_kind IN ('org', 'project') AND value = 'true'::jsonb
    ON CONFLICT DO NOTHING;
