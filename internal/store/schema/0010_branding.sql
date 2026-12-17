-- The panel's look: the server's own (owner '') and each reseller's (white label), with
-- the domain the reseller's clients open the panel at.
CREATE TABLE branding (
    owner     TEXT PRIMARY KEY,         -- '' = the server, else a reseller's name
    name      TEXT NOT NULL DEFAULT '',
    color     TEXT NOT NULL DEFAULT '',  -- #rrggbb
    domain    TEXT NOT NULL DEFAULT '',
    logo      BLOB,
    logo_type TEXT NOT NULL DEFAULT '',  -- image/png | image/jpeg | image/webp
    updated   INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX branding_domain ON branding(domain) WHERE domain <> '';
