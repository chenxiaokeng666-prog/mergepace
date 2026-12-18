-- Who claimed each lease: "token:<nonce>" for an access key, "shared" for
-- the shared MERGEPACE_API_TOKEN, "account:<id>" for a connector session.
-- Older rows have none ('') and keep the old rules until they expire.
ALTER TABLE leases ADD COLUMN IF NOT EXISTS holder text NOT NULL DEFAULT '';
