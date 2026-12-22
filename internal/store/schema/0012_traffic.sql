-- Sites' traffic per account and calendar month (UTC), in bytes: request plus response, from
-- nginx's traffic log (agent op web.traffic). The user list's traff_used is this month's, in MiB.
CREATE TABLE traffic (
    account TEXT NOT NULL,
    month   TEXT NOT NULL,             -- YYYY-MM
    bytes   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (account, month)
);
