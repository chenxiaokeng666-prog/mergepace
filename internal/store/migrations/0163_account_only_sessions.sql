-- Account-only web sessions (#5328, part 4 of #982; docs/design/access,
-- "1. Who are you?" and "Sessions"): a session signed in only through an
-- organization's own sign-in ("Sign in with your company") belongs to an
-- account and has no code host sign-in, so no GitHub user, login or
-- token. Those columns are empty (NULL) for it; a session signed in with
-- GitHub fills them as before.
ALTER TABLE sign_in_sessions ALTER COLUMN user_id DROP NOT NULL;
ALTER TABLE sign_in_sessions ALTER COLUMN login DROP NOT NULL;
ALTER TABLE sign_in_sessions ALTER COLUMN token DROP NOT NULL;

-- Every account-only session names its account.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sign_in_sessions_account_or_user') THEN
        ALTER TABLE sign_in_sessions ADD CONSTRAINT sign_in_sessions_account_or_user
            CHECK (user_id IS NOT NULL OR account_id IS NOT NULL);
    END IF;
END $$;
