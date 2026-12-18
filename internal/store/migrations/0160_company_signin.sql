-- Company sign-in (#5327, part 3 of #982; docs/design/access/README.md,
-- "1. Who are you?", "Sessions" and "Data"): an organization's own
-- sign-in provider, and which organization and tenant each sign-in in a
-- web session came through. Nothing reads them yet (part 4 wires them).
--
-- company_signins: at most one per organization (its primary key).
--   * provider_config is the provider config's ID that grants to its
--     groups and session sign-ins name; one organization's only;
--   * kind is the adapter (oidc), options its options as the adapter reads
--     them (issuer, client ID, tenants, domains, group claim);
--   * sealed_secret is the client secret as secret.Sealer sealed it, never
--     the secret in the clear;
--   * required is whether the organization requires its sign-in;
--   * set_by and set_by_login are who set it (store.Who), set_at when.
CREATE TABLE IF NOT EXISTS company_signins (
    org_id          uuid PRIMARY KEY,
    provider_config text NOT NULL UNIQUE CHECK (char_length(provider_config) BETWEEN 1 AND 200),
    kind            text NOT NULL CHECK (kind IN ('oidc')),
    options         jsonb NOT NULL DEFAULT '{}',
    sealed_secret   bytea NOT NULL,
    required        boolean NOT NULL DEFAULT false,
    set_by          text NOT NULL,
    set_by_login    text NOT NULL DEFAULT '',
    set_at          timestamptz NOT NULL
);

-- A sign-in through an organization's own provider names that
-- organization (org_id, NULL for a code host or a server-level method)
-- and the tenant or issuer the provider verified.
ALTER TABLE session_signins ADD COLUMN IF NOT EXISTS org_id uuid;
ALTER TABLE session_signins ADD COLUMN IF NOT EXISTS tenant text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS session_signins_org ON session_signins (org_id) WHERE org_id IS NOT NULL;

-- Both go with their organization. Migration 0158 makes orgs before this
-- one everywhere but in a test that leaves the levels migrations out
-- (TestLevelsMigration), so the references are added only when orgs is
-- Mergepace's own organizations (org_links is there), as 0159 checks.
DO $$
BEGIN
    IF to_regclass('org_links') IS NOT NULL THEN
        IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'company_signins_org_fkey') THEN
            ALTER TABLE company_signins ADD CONSTRAINT company_signins_org_fkey FOREIGN KEY (org_id) REFERENCES orgs (id) ON DELETE CASCADE;
        END IF;
        IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'session_signins_org_fkey') THEN
            ALTER TABLE session_signins ADD CONSTRAINT session_signins_org_fkey FOREIGN KEY (org_id) REFERENCES orgs (id) ON DELETE CASCADE;
        END IF;
    END IF;
END $$;
