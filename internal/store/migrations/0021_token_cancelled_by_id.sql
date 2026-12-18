-- Who cancelled an agent token by account ID, not only login (#390):
-- logins can be renamed and taken by someone else. cancelled_by stays, as
-- the name people see. 0 when unknown (no sign-in, or cancelled before
-- this). The maker's ID is maker_id (kept since #481).
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS cancelled_by_id bigint NOT NULL DEFAULT 0;
