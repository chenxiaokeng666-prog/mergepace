-- A launcher's tier (issue #82): light, standard or strong. Work that needs
-- a tier is started on a launcher of that tier or stronger, never weaker.
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS tier text NOT NULL DEFAULT 'standard'
    CHECK (tier IN ('light', 'standard', 'strong'));
