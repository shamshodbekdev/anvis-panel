-- Let's Encrypt orders: what was asked, and where the order stands. The certificate row
-- (certificates) shows the state to the panel's clients; this row drives the worker.
CREATE TABLE cert_orders (
    account    TEXT NOT NULL,
    name       TEXT NOT NULL,              -- the certificate's name
    site       TEXT NOT NULL DEFAULT '',   -- put the certificate on this site once issued ('' = no)
    names      TEXT NOT NULL,              -- names to certify, space separated, subject first
    email      TEXT NOT NULL DEFAULT '',
    keylen     INTEGER NOT NULL DEFAULT 2048,
    state      TEXT NOT NULL,              -- pending | issued | failed
    attempts   INTEGER NOT NULL DEFAULT 0, -- orders sent to the CA
    next_at    INTEGER NOT NULL DEFAULT 0, -- unix time of the next try (pending)
    error      TEXT NOT NULL DEFAULT '',   -- the last failure, for the logs view
    started_at TEXT NOT NULL,              -- when the order was (re)started
    updated_at TEXT NOT NULL,
    PRIMARY KEY (account, name)
);
CREATE INDEX cert_orders_due ON cert_orders(state, next_at);
