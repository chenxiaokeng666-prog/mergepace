-- A single pull request that failed alone in a red train's split is tested
-- once more (#5871); its pass counts as a flaky check only when the retry
-- tested the same commits as the failed first run (#6271). Saved with the
-- retry train, so a restart or another server copy decides the same:
--   retry_base the base branch's head the failed first run was made from;
--   retry_head the pull request's head the failed first run tested.
-- '' on a train saved before these: its pass counts as no flaky check.
ALTER TABLE merge_trains ADD COLUMN IF NOT EXISTS retry_base text NOT NULL DEFAULT '';
ALTER TABLE merge_trains ADD COLUMN IF NOT EXISTS retry_head text NOT NULL DEFAULT '';
