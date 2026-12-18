-- A split agreed on its own (#4973, set-aside part 3): when nobody answers
-- a split proposal within 24 hours of when it was kept (created), Mergepace
-- marks it agreed here and writes nothing to the repository itself; the
-- next planner start files the tasks (start_info's apply_split). The time
-- is saved, so a restart or another server copy keeps it. An agreed split
-- stays new until a person decides it or it is dropped.
ALTER TABLE proposals ADD COLUMN IF NOT EXISTS agreed_at timestamptz;
