-- Accounts that exist only in the panel (resellers: they have no system user, no home
-- and no sites of their own) sign in with an Argon2id hash kept here. Hosting accounts
-- keep '' and are checked against the system's shadow file by the agent.
ALTER TABLE accounts ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';
