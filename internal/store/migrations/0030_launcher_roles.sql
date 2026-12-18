-- Every role a launcher serves (launch design, "Launchers serve several
-- roles"): builder, reviewer. Empty for launchers saved before, which keep
-- serving their one role (the role column) unchanged.
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS roles text[] NOT NULL DEFAULT '{}';
