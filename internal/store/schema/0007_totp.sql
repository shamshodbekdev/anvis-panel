-- Two-factor sign-in (TOTP) of staff and hosting accounts. A secret is pending until
-- its owner proves it with a code; last_step makes each code work once. Recovery
-- codes are kept as hashes and spent on use.
CREATE TABLE totp (
    name       TEXT PRIMARY KEY,
    secret     TEXT NOT NULL,           -- base32
    enabled    INTEGER NOT NULL DEFAULT 0,
    last_step  INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL         -- unix seconds
);
CREATE TABLE totp_recovery (
    name TEXT NOT NULL,
    hash TEXT NOT NULL,                 -- sha256 hex of the code
    PRIMARY KEY (name, hash)
);
