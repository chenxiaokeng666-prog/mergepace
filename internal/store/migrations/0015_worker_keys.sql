-- Worker and start keys (#465, docs/design/launch "Fewer steps to start
-- agents"): kind is '' for an access key, 'worker' or 'start'; a worker key
-- has one role and its repositories (repo is ''); a start key names its
-- worker key (parent). maker_id is the maker's GitHub account ID (0 for
-- keys saved before it was kept).
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS role text NOT NULL DEFAULT '';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS repos text[] NOT NULL DEFAULT '{}';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS parent text NOT NULL DEFAULT '';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS maker_id bigint NOT NULL DEFAULT 0;
