-- Organizations made in Mergepace (docs/design/orgs/README.md, "The
-- model", "On a shared server", "Moving today's data", build step 2):
--   * today's orgs (a code host's owner: a GitHub organization or
--     personal account) becomes host_owners, a code account;
--   * orgs is now Mergepace's own organization: a UUIDv7, a name unique
--     per server whatever the letter case, a slug for its address, who
--     made it and when;
--   * org_links links a code account to at most one organization (its
--     primary key is the code account);
--   * org_old_slugs keeps a renamed organization's old slugs for 90 days,
--     so its old address redirects and no other organization takes it;
--   * projects (and deleted projects) carry their organization's ID;
--     settings at an organization (level_settings and their history with
--     level_kind 'org') are kept under its ID, versions and history
--     unchanged; org_keys and org_repos carry it next to the login they
--     are found by today.
-- The move: one organization for each code account, named after its
-- login (slug = the login, so /o/{login} keeps working), linked to it,
-- its projects and settings moved to it. Safe to run again: it makes an
-- organization only for a code account with none, and moves only rows
-- still keyed by the code account. The time is recorded in
-- levels_migration (orgs_moved_at).

DO $$
BEGIN
    IF to_regclass('host_owners') IS NULL THEN
        ALTER TABLE orgs RENAME TO host_owners;
        ALTER TABLE host_owners RENAME CONSTRAINT orgs_pkey TO host_owners_pkey;
        IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'orgs_kind_check') THEN
            ALTER TABLE host_owners RENAME CONSTRAINT orgs_kind_check TO host_owners_kind_check;
        END IF;
        ALTER INDEX IF EXISTS orgs_login RENAME TO host_owners_login;
    END IF;
END $$;

-- An organization made in Mergepace.
CREATE TABLE IF NOT EXISTS orgs (
    id            uuid PRIMARY KEY,                -- UUIDv7, made by Mergepace
    name          text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60 AND name = btrim(name)),
    slug          text NOT NULL CHECK (char_length(slug) BETWEEN 1 AND 60 AND slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    made_by_id    text NOT NULL DEFAULT '',        -- the account ID on the code host, '' for Mergepace itself
    made_by_login text NOT NULL DEFAULT '',
    made_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS orgs_name ON orgs (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS orgs_slug ON orgs (slug);

-- A code account linked to an organization: at most one each (the
-- primary key), gone with the organization. A code account linked here
-- may have no host_owners row yet (one known only from its projects or
-- settings): that row is written by what the code host says only.
CREATE TABLE IF NOT EXISTS org_links (
    host            text NOT NULL,
    owner_id        text NOT NULL,
    org_id          uuid NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    linked_by_id    text NOT NULL DEFAULT '',
    linked_by_login text NOT NULL DEFAULT '',
    linked_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (host, owner_id)
);
CREATE INDEX IF NOT EXISTS org_links_org ON org_links (org_id);
-- Callers still name an organization's level by its code account's level
-- key (store.OrgKey, host:owner_id): found through this index.
CREATE UNIQUE INDEX IF NOT EXISTS org_links_level_key ON org_links ((host || ':' || owner_id));

-- A renamed organization's old slugs, until 90 days after the rename.
CREATE TABLE IF NOT EXISTS org_old_slugs (
    slug   text PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    until  timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS org_old_slugs_org ON org_old_slugs (org_id);

ALTER TABLE projects ADD COLUMN IF NOT EXISTS org_id uuid REFERENCES orgs (id);
CREATE INDEX IF NOT EXISTS projects_org ON projects (org_id);
ALTER TABLE deleted_projects ADD COLUMN IF NOT EXISTS org_id uuid;
ALTER TABLE org_keys ADD COLUMN IF NOT EXISTS org_id uuid;
CREATE INDEX IF NOT EXISTS org_keys_org_id ON org_keys (org_id);
ALTER TABLE org_repos ADD COLUMN IF NOT EXISTS org_id uuid;
CREATE INDEX IF NOT EXISTS org_repos_org_id ON org_repos (org_id) WHERE freed IS NULL;
ALTER TABLE levels_migration ADD COLUMN IF NOT EXISTS orgs_moved_at timestamptz;

-- The move.
DO $$
DECLARE
    a      record;
    base   text;
    nm     text;
    sl     text;
    n      integer;
    new_id uuid;
BEGIN
    -- Every code account: those with a row, and those known only from
    -- their projects or their settings (no login: named by host and ID).
    FOR a IN SELECT c.host, c.owner_id, coalesce(max(h.owner_login), '') AS owner_login FROM (
            SELECT host, owner_id FROM host_owners
            UNION SELECT host, owner_id FROM projects WHERE host <> '' AND owner_id <> ''
            UNION SELECT substring(level_key FROM '^(.*):[^:]*$'), substring(level_key FROM '[^:]*$')
                FROM level_settings WHERE level_kind = 'org' AND level_key ~ '^.+:[^:]+$'
        ) c LEFT JOIN host_owners h ON h.host = c.host AND h.owner_id = c.owner_id
        WHERE NOT EXISTS (SELECT 1 FROM org_links l WHERE l.host = c.host AND l.owner_id = c.owner_id)
        GROUP BY c.host, c.owner_id
        ORDER BY c.host, c.owner_id
    LOOP
        -- The name: the login, else the host and ID; another host's
        -- account with the same login gets its host after it.
        base := left(btrim(CASE WHEN a.owner_login <> '' THEN a.owner_login ELSE a.host || ' ' || a.owner_id END), 60);
        nm := base;
        n := 1;
        WHILE EXISTS (SELECT 1 FROM orgs WHERE lower(name) = lower(nm)) LOOP
            n := n + 1;
            nm := left(base, 60 - char_length(' (' || a.host || ' ' || n || ')')) || ' (' || a.host || ' ' || n || ')';
        END LOOP;
        -- The slug: the login in lower case, with anything but letters
        -- and digits as one '-'; -2, -3 … when taken.
        base := left(btrim(regexp_replace(lower(CASE WHEN a.owner_login <> '' THEN a.owner_login ELSE a.host || '-' || a.owner_id END),
            '[^a-z0-9]+', '-', 'g'), '-'), 50);
        base := btrim(base, '-');
        IF base = '' THEN
            base := 'org';
        END IF;
        sl := base;
        n := 1;
        WHILE EXISTS (SELECT 1 FROM orgs WHERE slug = sl) OR EXISTS (SELECT 1 FROM org_old_slugs WHERE slug = sl) LOOP
            n := n + 1;
            sl := base || '-' || n;
        END LOOP;
        -- A UUIDv7: the time in milliseconds, then random bits.
        new_id := encode(set_bit(set_bit(overlay(uuid_send(gen_random_uuid())
            PLACING substring(int8send(floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint) FROM 3) FROM 1 FOR 6),
            52, 1), 53, 1), 'hex')::uuid;
        INSERT INTO orgs (id, name, slug) VALUES (new_id, nm, sl);
        INSERT INTO org_links (host, owner_id, org_id) VALUES (a.host, a.owner_id, new_id);
    END LOOP;
END $$;

-- Projects, settings and history, keys and places of each code account
-- move to its organization.
UPDATE projects p SET org_id = l.org_id FROM org_links l
    WHERE p.org_id IS NULL AND l.host = p.host AND l.owner_id = p.owner_id;
UPDATE deleted_projects p SET org_id = l.org_id FROM org_links l
    WHERE p.org_id IS NULL AND l.host = p.host AND l.owner_id = p.owner_id;
UPDATE level_settings s SET level_key = l.org_id::text FROM org_links l
    WHERE s.level_kind = 'org' AND s.level_key = l.host || ':' || l.owner_id;
UPDATE level_settings_history s SET level_key = l.org_id::text FROM org_links l
    WHERE s.level_kind = 'org' AND s.level_key = l.host || ':' || l.owner_id;
-- org_keys and org_repos name a code account by its login in lower case,
-- with no host: org_id_of_login is the organization of the one code
-- account with that login (none when another host's account shares it,
-- or it is linked to none). Their rows get it when they are added or
-- their login changes (the triggers), and when the code account is
-- linked or unlinked (store.fillOrgIDs).
CREATE OR REPLACE FUNCTION org_id_of_login(login text) RETURNS uuid LANGUAGE sql STABLE AS $f$
    SELECT min(l.org_id::text)::uuid FROM host_owners h
        JOIN org_links l ON l.host = h.host AND l.owner_id = h.owner_id
        WHERE h.owner_login <> '' AND lower(h.owner_login) = lower(login)
        HAVING count(*) = 1
$f$;
CREATE OR REPLACE FUNCTION org_id_by_login_before() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
    IF TG_OP = 'INSERT' AND NEW.org_id IS NOT NULL THEN
        RETURN NEW;
    END IF;
    NEW.org_id := org_id_of_login(NEW.org);
    RETURN NEW;
END
$f$;
CREATE OR REPLACE TRIGGER org_keys_org_id BEFORE INSERT OR UPDATE OF org ON org_keys
    FOR EACH ROW EXECUTE FUNCTION org_id_by_login_before();
CREATE OR REPLACE TRIGGER org_repos_org_id BEFORE INSERT OR UPDATE OF org ON org_repos
    FOR EACH ROW EXECUTE FUNCTION org_id_by_login_before();
UPDATE org_keys SET org_id = org_id_of_login(org) WHERE org_id IS NULL;
UPDATE org_repos SET org_id = org_id_of_login(org) WHERE org_id IS NULL;

UPDATE levels_migration SET orgs_moved_at = now() WHERE orgs_moved_at IS NULL;
