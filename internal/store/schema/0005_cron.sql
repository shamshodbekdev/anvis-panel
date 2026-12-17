-- Cron jobs (milestone 6). The node's crontab is written whole from these rows, in id
-- order; a job's id is its key in the panel (scheduler elid).
CREATE TABLE cron_jobs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    account     TEXT NOT NULL,
    schedule    TEXT NOT NULL,          -- five crontab fields or @daily, @reboot, …
    command     TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    active      INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX cron_jobs_account ON cron_jobs(account);
