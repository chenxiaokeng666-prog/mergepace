-- Repository-owned agent keys (#388, docs/design/access "Repository-owned
-- keys"): made by an admin, they keep working for 7 days after that admin
-- loses admin access (lost_admin is when Mergepace first saw it), unless
-- another admin replaces them.
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS owned boolean NOT NULL DEFAULT false;
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS lost_admin timestamptz;
