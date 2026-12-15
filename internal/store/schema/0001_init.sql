-- AnvisPanel store, version 1.
-- Limits and the long tail of per-object options are JSON objects: the set of limit_*
-- keys follows the presets, and the protocol sends them back verbatim.

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE presets (
    name    TEXT PRIMARY KEY,
    level   INTEGER NOT NULL,                 -- 16 user preset, 24 reseller preset
    comment TEXT NOT NULL DEFAULT '',
    limits  TEXT NOT NULL DEFAULT '{}'        -- {"limit_quota": "1024", ...}
);

CREATE TABLE accounts (
    name           TEXT PRIMARY KEY,
    level          INTEGER NOT NULL,          -- 16 user, 24 reseller, 30 admin
    owner          TEXT NOT NULL DEFAULT '',  -- reseller name, '' = the provider
    preset         TEXT NOT NULL DEFAULT '',
    uid            INTEGER NOT NULL DEFAULT 0,
    gid            INTEGER NOT NULL DEFAULT 0,
    home           TEXT NOT NULL DEFAULT '',
    shell          TEXT NOT NULL DEFAULT '',
    fullname       TEXT NOT NULL DEFAULT '',
    comment        TEXT NOT NULL DEFAULT '',
    active         INTEGER NOT NULL DEFAULT 1,
    created_at     TEXT NOT NULL DEFAULT '',
    limits         TEXT NOT NULL DEFAULT '{}',
    quota_used_mb  REAL NOT NULL DEFAULT 0,
    quota_total_mb REAL NOT NULL DEFAULT 0
);
CREATE INDEX accounts_owner ON accounts(owner);

CREATE TABLE sites (
    name          TEXT PRIMARY KEY,           -- ASCII (punycode) name
    name_idn      TEXT NOT NULL DEFAULT '',
    account       TEXT NOT NULL,
    docroot       TEXT NOT NULL DEFAULT '',
    email         TEXT NOT NULL DEFAULT '',
    ipaddr        TEXT NOT NULL DEFAULT '',
    php           INTEGER NOT NULL DEFAULT 0,
    php_mode      TEXT NOT NULL DEFAULT '',
    php_version   TEXT NOT NULL DEFAULT '',
    secure        INTEGER NOT NULL DEFAULT 0,
    ssl_cert      TEXT NOT NULL DEFAULT '',
    redirect_http INTEGER NOT NULL DEFAULT 0,
    active        INTEGER NOT NULL DEFAULT 1,
    options       TEXT NOT NULL DEFAULT '{}'  -- gzip, cache, hsts, ... as the panel names them
);
CREATE INDEX sites_account ON sites(account);

CREATE TABLE site_aliases (
    name TEXT PRIMARY KEY,
    site TEXT NOT NULL REFERENCES sites(name) ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX site_aliases_site ON site_aliases(site);

CREATE TABLE certificates (
    account     TEXT NOT NULL,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL,                -- ssl_existing | ssl_selfsigned | ssl_csr
    names       TEXT NOT NULL DEFAULT '',     -- covered names, space separated
    not_after   TEXT NOT NULL DEFAULT '',     -- YYYY-MM-DD
    letsencrypt INTEGER NOT NULL DEFAULT 0,
    le_state    TEXT NOT NULL DEFAULT '',     -- '' | processing | verifying | issued | failed
    PRIMARY KEY (account, name)
);

CREATE TABLE mail_domains (
    name    TEXT PRIMARY KEY,
    account TEXT NOT NULL,
    active  INTEGER NOT NULL DEFAULT 1,
    options TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX mail_domains_account ON mail_domains(account);

CREATE TABLE mailboxes (
    domain     TEXT NOT NULL REFERENCES mail_domains(name) ON DELETE CASCADE ON UPDATE CASCADE,
    name       TEXT NOT NULL,                 -- local part
    maxsize_mb REAL NOT NULL DEFAULT 0,       -- 0 = unlimited
    used_mb    REAL NOT NULL DEFAULT 0,
    active     INTEGER NOT NULL DEFAULT 1,
    note       TEXT NOT NULL DEFAULT '',
    aliases    TEXT NOT NULL DEFAULT '[]',
    forwards   TEXT NOT NULL DEFAULT '[]',
    PRIMARY KEY (domain, name)
);

CREATE TABLE databases (
    server  TEXT NOT NULL,                    -- MySQL | PostgreSQL
    name    TEXT NOT NULL,
    account TEXT NOT NULL,
    PRIMARY KEY (server, name)
);
CREATE INDEX databases_account ON databases(account);

CREATE TABLE db_users (
    server  TEXT NOT NULL,
    name    TEXT NOT NULL,
    account TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (server, name)
);

CREATE TABLE ftp_users (
    name    TEXT PRIMARY KEY,
    account TEXT NOT NULL,
    home    TEXT NOT NULL DEFAULT '',
    active  INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE dns_domains (
    name    TEXT PRIMARY KEY,
    account TEXT NOT NULL,
    dtype   TEXT NOT NULL DEFAULT 'master'
);
CREATE INDEX dns_domains_account ON dns_domains(account);

-- AnvisPanel's own staff and API logins (the platform's services sign in as one).
CREATE TABLE staff (
    name          TEXT PRIMARY KEY,
    level         INTEGER NOT NULL DEFAULT 30,
    password_hash TEXT NOT NULL,
    created_at    TEXT NOT NULL
);

CREATE TABLE audit_log (
    id     INTEGER PRIMARY KEY AUTOINCREMENT,
    at     TEXT NOT NULL,
    actor  TEXT NOT NULL,
    ip     TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    params TEXT NOT NULL DEFAULT '{}',        -- secrets already stripped
    result TEXT NOT NULL DEFAULT 'ok'
);
