-- Per-organization sealing keys (#983; docs/design/access/README.md,
-- "Secrets"): on a hosted server each organization's secrets (its
-- launchers' and its repositories' connections') are sealed with a random
-- key of its own, kept here wrapped by a key derived from the server key
-- (internal/integration/secret, orgkeys.go), never in the clear:
--   * id is the key's ID (16 random bytes in hex), carried by every secret
--     sealed with it, so a secret finds its key without its organization;
--   * org is the organization's login in lower case, as the organization
--     deletes match it: deleting its data deletes its key first, and with
--     it every secret sealed with it, on their own;
--   * rewrapped is when rotating the server key last re-wrapped it.
CREATE TABLE IF NOT EXISTS org_keys (
	id        text PRIMARY KEY,
	org       text NOT NULL UNIQUE,
	wrapped   bytea NOT NULL,
	created   timestamptz NOT NULL DEFAULT now(),
	rewrapped timestamptz
);
