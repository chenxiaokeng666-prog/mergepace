-- The git host's time of the text a person approved (#5503): the task's
-- updated_at as Mergepace read it for that approval (an Accept press's
-- read, or a label or edit delivery). The router tells a cached list's
-- older read from an edit made after the approval by comparing the listed
-- updated_at with this time, both the git host's clock, never with
-- approved_at (an Accept press saves that at the server's clock). NULL
-- when it isn't known (rows from before this, or a delivery without a
-- time): then a text that differs counts as edited (fail closed).
ALTER TABLE task_label_edits ADD COLUMN IF NOT EXISTS approved_host_at timestamptz;
