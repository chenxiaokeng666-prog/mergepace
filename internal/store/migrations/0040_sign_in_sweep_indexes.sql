-- Indexes for the sign-in sweep (DeleteExpiredSignIns, about every 5
-- minutes, #1258): it deletes notes nobody came back for by their time,
-- and wrong password tries by when their wait ends, so neither reads the
-- whole table.
CREATE INDEX IF NOT EXISTS device_notices_at ON device_notices (at);
CREATE INDEX IF NOT EXISTS password_tries_blocked ON password_tries (blocked);
