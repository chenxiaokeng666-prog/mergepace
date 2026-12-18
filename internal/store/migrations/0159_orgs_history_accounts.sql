-- Organizations for code accounts known only from settings history
-- (#5275). Migration 0158 gave an organization to every code account in
-- host_owners, projects and level_settings, but not to one known only
-- from level_settings_history rows (its setting was removed, and it has
-- no project or host_owners row): its history rows stayed keyed by the
-- code account (host:owner_id), so its organization's History showed
-- none of them.
--
-- This makes their organizations and links the way 0158 does (named
-- after the login, else the host and ID; another organization's name
-- gets " (host n)" after it; the slug from the same, -2, -3 … when
-- taken), with one difference: a name with " (host n)" after it is cut
-- as store.freeName cuts it (at least 1 character of the base kept, the
-- whole name at most 60 characters), so a long host configuration ID
-- names an organization as Go would. A name that still can't be used
-- (it would start or end with a space) counts as taken; after 1000 tries
-- the code account is left as it is, as freeName gives up then.
--
-- Safe to run again: it makes an organization only for a code account
-- linked to none, and moves only history rows still keyed by a code
-- account. Accounts 0158 moved are linked already, so nothing of theirs
-- changes.

DO $$
DECLARE
    a      record;
    base   text;
    nm     text;
    sfx    text;
    keep   integer;
    sl     text;
    n      integer;
    found  boolean;
    new_id uuid;
BEGIN
    -- Nothing to do before the levels tables and 0158's are there (only a
    -- test runs migrations out of order).
    IF to_regclass('level_settings_history') IS NULL OR to_regclass('org_links') IS NULL THEN
        RETURN;
    END IF;
    -- The lock store.ensureOrg makes organizations under, so a server
    -- copy saving a setting doesn't take the same name or slug meanwhile.
    PERFORM pg_advisory_xact_lock(hashtextextended('orgs:names', 0));
    FOR a IN SELECT c.host, c.owner_id, coalesce(max(h.owner_login), '') AS owner_login FROM (
            SELECT DISTINCT substring(level_key FROM '^(.*):[^:]*$') AS host, substring(level_key FROM '[^:]*$') AS owner_id
                FROM level_settings_history WHERE level_kind = 'org' AND level_key ~ '^.+:[^:]+$'
        ) c LEFT JOIN host_owners h ON h.host = c.host AND h.owner_id = c.owner_id
        WHERE NOT EXISTS (SELECT 1 FROM org_links l WHERE l.host = c.host AND l.owner_id = c.owner_id)
        GROUP BY c.host, c.owner_id
        ORDER BY c.host, c.owner_id
    LOOP
        -- The name's base: the login when it is a name (orgs.CheckName),
        -- else the host and ID, at most 60 characters.
        base := btrim(a.owner_login);
        IF base = '' OR char_length(base) > 60 OR base !~ '[[:alnum:]]' OR base ~ '[[:cntrl:]]' THEN
            base := btrim(left(a.host || ' ' || a.owner_id, 60));
        END IF;
        found := false;
        FOR n IN 1..1000 LOOP
            IF n = 1 THEN
                nm := base;
            ELSE
                sfx := ' (' || a.host || ' ' || n || ')';
                keep := greatest(1, 60 - char_length(sfx));
                nm := left(btrim(left(base, keep)) || sfx, 60);
            END IF;
            IF nm <> '' AND nm = btrim(nm)
                    AND NOT EXISTS (SELECT 1 FROM orgs WHERE lower(name) = lower(nm)) THEN
                found := true;
                EXIT;
            END IF;
        END LOOP;
        IF NOT found THEN
            RAISE NOTICE 'no free organization name for code account %:%', a.host, a.owner_id;
            CONTINUE;
        END IF;
        -- The slug, as 0158 makes it.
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
    -- Their history moves to their organization.
    UPDATE level_settings_history s SET level_key = l.org_id::text FROM org_links l
        WHERE s.level_kind = 'org' AND s.level_key = l.host || ':' || l.owner_id;
END $$;
