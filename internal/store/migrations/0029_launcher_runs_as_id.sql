-- The account ID of the login a launcher runs as (runs_as, 0018), read from
-- the code host when the launcher is added (#796): only that account's
-- connector call-in ties a start to the connector and owns its usage, even
-- after its login is renamed, and not whoever takes the old login. 0 for
-- launchers saved before, which keep comparing by login.
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS runs_as_id bigint NOT NULL DEFAULT 0;
