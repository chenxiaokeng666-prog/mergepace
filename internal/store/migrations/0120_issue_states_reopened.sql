-- A reopened prerequisite keeps a mark (#3720): the "reopened" event no
-- longer only deletes the issue's issue_states row, which another server
-- copy that read the issue as closed just before could write back. It
-- sets reopened_at instead (inserting the row if there is none), and a
-- row whose reopened_at is at or after its read_at counts as open. A save
-- whose read_at isn't after the mark is refused, so only a read made after
-- the reopen (the issue closed again) counts as closed. The writers delete
-- marks with the rows, by the newer of the two times.
ALTER TABLE issue_states ADD COLUMN IF NOT EXISTS reopened_at timestamptz;
