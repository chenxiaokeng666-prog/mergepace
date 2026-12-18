-- The GitHub login whose connector sessions a launcher's runs use (#486):
-- only that login's first connector call-in ties a start to it, so naming
-- a start ID (shown on the board) doesn't take its usage reports. '' when
-- the runs don't use the connector, or it isn't set.
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS runs_as text NOT NULL DEFAULT '';
