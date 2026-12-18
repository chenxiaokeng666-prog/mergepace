-- Whether a reviewer start's run asked start_info again after its approval
-- key was already given, and so got none that time (#3202). It only lets
-- web.ReviewersCantApprove say a launcher it already holds is held for runs
-- that got no key (no_key) rather than for the same account; it never
-- changes which runs are passed over or when a launcher is held.
-- false for every start made before; it has a default and no rewrite.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS key_asked_again boolean NOT NULL DEFAULT false;
