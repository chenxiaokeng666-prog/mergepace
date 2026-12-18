-- Entries Mergepace finds in each repository's default branch (ui design,
-- "Lists found in each repository", #1360): the risky and generated
-- patterns its own files call for, with where each came from, saved with
-- the head they came from so a restart and every server copy use the same
-- ones. repo is in lower case. head is the commit of the tree they came
-- from (the last read in full when complete); cut_short is set when the
-- latest tree read was cut short; read_at is when that tree's head was
-- read. lists is codehost.Found's lists as JSON. A new table, so older
-- copies are unaffected.
CREATE TABLE IF NOT EXISTS found_entries (
    repo      text PRIMARY KEY,
    head      text NOT NULL,
    complete  boolean NOT NULL,
    cut_short boolean NOT NULL,
    read_at   timestamptz NOT NULL,
    lists     jsonb NOT NULL,
    saved_at  timestamptz NOT NULL DEFAULT now()
);
