-- The numbers behind an applied auto suggestion ("Most pull requests at
-- once: 4"), saved with the change so the notice, the digest and the
-- status issue all say the same "because" (#4934). Empty for rows made
-- before this column.
ALTER TABLE suggestions_applied ADD COLUMN IF NOT EXISTS because text NOT NULL DEFAULT '';
