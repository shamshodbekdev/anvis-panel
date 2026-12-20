-- Programs an account runs in its container (docs/HOSTING-CONTAINERS.md): Python and Node.js
-- backends of sites, Telegram bots, workers. The node's apps.json is written whole from these
-- rows (container.apps); an app's name is its key there and in its log's file name.
CREATE TABLE apps (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    account TEXT NOT NULL,
    name    TEXT NOT NULL,             -- a-z 0-9 - _, at most 40
    runtime TEXT NOT NULL,             -- python | node | other
    version TEXT NOT NULL DEFAULT '',  -- 3.12, 22 …; '' for other
    command TEXT NOT NULL,             -- run by bash in dir, in the foreground
    dir     TEXT NOT NULL DEFAULT '',  -- inside the home, relative; '' = the home
    env     TEXT NOT NULL DEFAULT '',  -- KEY=value lines
    socket  INTEGER NOT NULL DEFAULT 0,-- listens on $ANVIS_SOCKET for a site
    domain  TEXT NOT NULL DEFAULT '',  -- the account's site it serves (socket apps), or ''
    active  INTEGER NOT NULL DEFAULT 1,
    UNIQUE (account, name)
);
CREATE INDEX apps_account ON apps(account);

-- Accounts whose processes run in their own container (moved by staff: anvis.container.move).
CREATE TABLE account_containers (
    account  TEXT PRIMARY KEY,
    moved_at INTEGER NOT NULL            -- unix seconds
);

-- An account's own Redis in its container (memory in MB; no row or 0: none).
CREATE TABLE account_redis (
    account   TEXT PRIMARY KEY,
    memory_mb INTEGER NOT NULL
);
