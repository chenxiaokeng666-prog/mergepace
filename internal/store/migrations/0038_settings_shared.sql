-- Each repository's settings are written when they change and read by every
-- server copy (#919). version counts the changes of one row, so a write
-- based on an older copy of it is refused; repo_settings_version counts
-- every change of any row, so each copy reads it every 10 seconds and
-- reads the rows again only when it moved.
ALTER TABLE repo_settings ADD COLUMN IF NOT EXISTS version bigint NOT NULL DEFAULT 1;
CREATE TABLE IF NOT EXISTS repo_settings_version (
    one     boolean PRIMARY KEY DEFAULT true CHECK (one),
    version bigint NOT NULL
);
INSERT INTO repo_settings_version (one, version) VALUES (true, 1) ON CONFLICT (one) DO NOTHING;
