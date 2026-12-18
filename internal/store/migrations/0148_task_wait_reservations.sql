-- A task whose wait for a pull request ended keeps the file it waited for
-- (#4977): when the pull request merges or closes, the wait's row (#3522)
-- isn't deleted but becomes a reservation, reserved_at set to when the
-- router saw the pull request ended. The next next_task or claim_task for
-- that task claims the file with its Paths and deletes the row; until then
-- other tasks needing the file are skipped. A row with reserved_at NULL is
-- still a wait. Rows stay bounded per repository as before (by age, from
-- reserved_at for a reservation, and by count).
ALTER TABLE task_waits ADD COLUMN IF NOT EXISTS reserved_at timestamptz;
