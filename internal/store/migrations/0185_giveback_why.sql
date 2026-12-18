-- Why a claim was given back (#6491): the one line the builder sent with
-- release_claim (why), '' when it sent none. It is the agent's own words,
-- outside text: shown where a set-aside task is (start_info's set_aside
-- rows, Today's Needs you), never acted on, and never part of the count.
ALTER TABLE task_givebacks ADD COLUMN IF NOT EXISTS why text NOT NULL DEFAULT '';
