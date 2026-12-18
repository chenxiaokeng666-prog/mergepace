-- Whether an organization deletion's last batch really failed (#2437):
-- fails also counts the batches that waited for its code host, so the
-- back-off stays as it was, but the Stop using page says "The last batch
-- didn't go through" only after a real failure. A deletion that knows its
-- code host never waits, so its fails are all real failures; one without
-- it can't tell them apart and starts as not failed.
ALTER TABLE org_deletes ADD COLUMN IF NOT EXISTS failed boolean NOT NULL DEFAULT false;
UPDATE org_deletes SET failed = true WHERE fails > 0 AND host <> '' AND finished IS NULL;
