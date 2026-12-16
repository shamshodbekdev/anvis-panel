-- Panel sign-ins (auth=<id>). Only a hash of the id is kept; who it is is resolved on
-- every request, so a suspension or a deletion ends the session at once.
CREATE TABLE sessions (
    id_hash    TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL,          -- staff | account
    created_at INTEGER NOT NULL,       -- unix seconds
    seen_at    INTEGER NOT NULL
);
CREATE INDEX sessions_name ON sessions(name);
