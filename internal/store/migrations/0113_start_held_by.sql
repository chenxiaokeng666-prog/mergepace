-- Why Mergepace refused the claim a start's run asked for (#3481): the open
-- pull request holding a file the run needed (held_by, held_file), or main
-- being broken (held_main). The dispatcher doesn't count such a start toward
-- a review's two builder tries, and starts one again once the holder is done.
-- claim_granted is set once any claim of the run was granted: its refusals
-- no longer count then. Every start made before has the defaults (none
-- refused), so it counts as before; the defaults need no rewrite.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS held_by integer NOT NULL DEFAULT 0;
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS held_file text NOT NULL DEFAULT '';
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS held_main boolean NOT NULL DEFAULT false;
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS claim_granted boolean NOT NULL DEFAULT false;
