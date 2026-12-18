-- Two more reasons Mergepace refused the claim a start's run asked for
-- (#4393), next to held_by and held_main (0113): another agent's claim
-- holding a file the run needed (held_claim, that claim's task, with
-- held_file), or the run's task being held for a person (held_person: its
-- Paths line needs a person's allow on Today, or can't be read). The
-- dispatcher starts no other fixer for that pull request until that claim
-- ends or the task is no longer held. Every start made before has the
-- defaults (neither reason), so it counts as before; the defaults need no
-- rewrite.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS held_claim text NOT NULL DEFAULT '';
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS held_person boolean NOT NULL DEFAULT false;
