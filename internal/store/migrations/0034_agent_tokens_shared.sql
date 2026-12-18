-- Keys live here for every server copy (#917): making, cancelling and
-- checking a key read and write these rows at once, instead of each copy
-- keeping its own list and saving it every few minutes. changed lets each
-- copy read only the rows changed since its last read; the other indexes
-- serve the per-repository and start key limits, cancelling a launcher's
-- start keys, and the server-wide limit.
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS changed timestamptz NOT NULL DEFAULT now();
CREATE INDEX IF NOT EXISTS agent_tokens_changed ON agent_tokens (changed);
CREATE INDEX IF NOT EXISTS agent_tokens_expires ON agent_tokens (expires);
CREATE INDEX IF NOT EXISTS agent_tokens_limit ON agent_tokens ((CASE
    WHEN kind = 'worker' AND cardinality(repos) > 0 THEN lower(repos[1])
    WHEN kind = 'start' THEN 'start:' || lower(repo)
    ELSE lower(repo) END), expires);
CREATE INDEX IF NOT EXISTS agent_tokens_parent ON agent_tokens (parent) WHERE kind = 'start';
