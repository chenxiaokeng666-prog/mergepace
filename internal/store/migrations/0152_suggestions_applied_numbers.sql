-- Suggestions that apply, follow-ups (#4993): notified says the admins'
-- notice of a change Mergepace made was delivered (or held by away mode).
-- One whose delivery failed stays false, and the next tick delivers it,
-- once (the notice's key holds the change's time). The numbers behind a
-- change are saved in because (0149), which the notice, the digest and
-- the status issue all read.
--
-- Rows saved before this column were notified when they were made (a
-- failure then was only logged): they count as notified, so no late
-- notice goes out after this migration. New rows start not notified.
ALTER TABLE suggestions_applied ADD COLUMN IF NOT EXISTS notified boolean NOT NULL DEFAULT true;
ALTER TABLE suggestions_applied ALTER COLUMN notified SET DEFAULT false;
