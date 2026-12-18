-- Server facts (#4547): small facts about the server itself, not about a
-- repository, saved so a restart or another server copy doesn't have to
-- work them out again. One row per fact:
--   * name is the fact (store.FactRotationFinished: a rotation of a server
--     secret finished while its old value is still set);
--   * value is what the fact says (for rotation_finished, the name of the
--     setting left to remove, such as MERGEPACE_TOKEN_KEY_OLD: never a
--     secret's value);
--   * sealed ties the fact to the server key in use when it was found
--     (for rotation_finished, the value sealed with that key: the setting's
--     name, never a secret), so a fact found under one key doesn't count
--     under another; empty when the fact needs no key;
--   * at is when it was found.
CREATE TABLE IF NOT EXISTS server_facts (
    name   text PRIMARY KEY,
    value  text NOT NULL,
    sealed bytea NOT NULL DEFAULT '',
    at     timestamptz NOT NULL
);
