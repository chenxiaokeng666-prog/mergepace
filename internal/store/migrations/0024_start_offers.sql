-- Starts through a waiting-worker launcher, on their way to a worker
-- (#470, docs/design/launch/README.md, "Delivery with acknowledgement"):
-- offered → answered (written to one worker's wait) → sent (that worker
-- confirmed) or failed. Kept with the start so they survive a restart.
-- state is '' for every other start.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS state text NOT NULL DEFAULT '';
-- The worker key (its nonce, never the key) the start was answered to;
-- '' while offered.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS holder text NOT NULL DEFAULT '';
-- How many times it was answered to a worker.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS offers integer NOT NULL DEFAULT 0;
-- When state last changed.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS state_at timestamptz;
-- The tier of worker it goes to.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS tier text NOT NULL DEFAULT '';
-- The sweep reads the starts still on their way, longest waiting first;
-- an acknowledgement finds its start by ID.
CREATE INDEX IF NOT EXISTS launcher_starts_live ON launcher_starts (state, state_at) WHERE state IN ('offered', 'answered');
CREATE INDEX IF NOT EXISTS launcher_starts_live_id ON launcher_starts (id) WHERE state = 'answered';
-- Silent starts per worker key.
CREATE INDEX IF NOT EXISTS launcher_starts_holder ON launcher_starts (holder, state_at DESC) WHERE state = 'sent' AND holder <> '';
