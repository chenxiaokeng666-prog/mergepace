-- Who made the key behind a claim (#481): for claim_granted events, the
-- maker's GitHub account ID and login (a connector session's own account),
-- so review.other_person can refuse approvals from the same person's keys.
-- 0 and '' when unknown (the shared token, older events).
ALTER TABLE events ADD COLUMN IF NOT EXISTS maker_id bigint NOT NULL DEFAULT 0;
ALTER TABLE events ADD COLUMN IF NOT EXISTS maker text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS events_claim_task ON events (lower(repo), lower(task)) WHERE kind = 'claim_granted';
