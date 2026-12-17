-- AnvisGuard in observe mode: one sample per account per minute, kept for a week.
-- cpu: % of one core; mem_mb: resident memory; io_kbs: storage KB/s; over: the plan
-- limits the sample was above ("cpu,pmem,nproc,io"), "" when within all.
CREATE TABLE guard_samples (
    account TEXT NOT NULL,
    at      INTEGER NOT NULL,           -- unix seconds
    cpu     REAL NOT NULL DEFAULT 0,
    mem_mb  REAL NOT NULL DEFAULT 0,
    procs   INTEGER NOT NULL DEFAULT 0,
    io_kbs  REAL NOT NULL DEFAULT 0,
    over    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (account, at)
);
CREATE INDEX guard_samples_at ON guard_samples(at);
