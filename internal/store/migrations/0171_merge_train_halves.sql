-- A red merge train splits in halves (#5871; docs/design/launch, "Merge
-- train when the code host has no queue", "Red train"): each half is
-- tested as its own train, one after another. Saved with the running train,
-- so a restart or another server copy carries on the split:
--   halves      the parts still to test after this train, in order
--               ([[{pr, head}]]);
--   retry_check the check that failed when this train's one pull request
--               was tested alone before ('' when this run isn't a retry);
--   blamed      the pull requests that failed alone in this split
--               ([{pr, head, check}]);
--   split_of    the red train the split began with (0: not a half).
ALTER TABLE merge_trains ADD COLUMN IF NOT EXISTS halves jsonb NOT NULL DEFAULT '[]';
ALTER TABLE merge_trains ADD COLUMN IF NOT EXISTS retry_check text NOT NULL DEFAULT '';
ALTER TABLE merge_trains ADD COLUMN IF NOT EXISTS blamed jsonb NOT NULL DEFAULT '[]';
ALTER TABLE merge_trains ADD COLUMN IF NOT EXISTS split_of integer NOT NULL DEFAULT 0;
