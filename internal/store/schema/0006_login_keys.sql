-- One-time sign-in keys (session.newkey): the billing system registers a key, the
-- browser signs in with it once. Only a hash of the key is kept.
CREATE TABLE login_keys (
    key_hash   TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    expires_at INTEGER NOT NULL        -- unix seconds
);
