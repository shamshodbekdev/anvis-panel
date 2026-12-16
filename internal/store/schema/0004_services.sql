-- Mail, FTP and database writes (milestone 5).
-- The servers' files lose a suspended mailbox's or FTP user's line, so the panel keeps
-- the password hash to write it back on resume (never the password).
ALTER TABLE mailboxes ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE mailboxes ADD COLUMN keep INTEGER NOT NULL DEFAULT 1; -- a copy stays with forwards
ALTER TABLE ftp_users ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';

-- Which database a user has every privilege on.
CREATE TABLE db_grants (
    server TEXT NOT NULL,
    db     TEXT NOT NULL,
    user   TEXT NOT NULL,
    PRIMARY KEY (server, db, user)
);
CREATE INDEX db_grants_user ON db_grants(server, user);
