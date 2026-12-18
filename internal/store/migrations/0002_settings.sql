-- Each repository's own settings, edited on the Settings page.
CREATE TABLE IF NOT EXISTS repo_settings (
    repo       text PRIMARY KEY,        -- lower case
    settings   jsonb NOT NULL,
    updated_at timestamptz NOT NULL
);
