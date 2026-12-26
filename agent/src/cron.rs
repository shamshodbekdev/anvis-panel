//! An account's cron jobs: cronie's spool file `/var/spool/cron/<account>` (root, 0600),
//! written whole from the panel's list, in the previous panel's layout: a `## description`
//! line above each job, `MAILTO=""` so that output is not mailed. A job that is switched
//! off, or every job of a suspended account, stays in the file commented out.
//!
//! cronie ignores a whole crontab when one line of it is wrong, so every schedule is
//! checked field by field before anything is written.

use crate::maps::{self, NewFile};
use crate::ops::Ops;
use crate::proto::{OpError, OpResult, failed, invalid};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;
use std::os::unix::fs::DirBuilderExt;
use std::path::PathBuf;

#[derive(Clone, Debug)]
pub struct CronConfig {
    /// cronie's per-user crontab directory.
    pub spool: String,
    /// The SHELL of an account in its container: a link to the agent, which runs each job
    /// there through the SSH gate (ssh::cron_shell).
    pub shell: String,
}

impl Default for CronConfig {
    fn default() -> Self {
        CronConfig {
            spool: "/var/spool/cron".into(),
            shell: "/usr/libexec/anvis/cron-shell".into(),
        }
    }
}

/// Jobs per account: more than any plan allows, small enough to keep the file small.
pub const MAX_JOBS: usize = 500;
const MAX_COMMAND: usize = 4096;
const MAX_DESCRIPTION: usize = 512;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Job {
    /// Five crontab fields ("*/5 * * * *") or one of @hourly, @daily, @weekly,
    /// @monthly, @yearly, @annually, @midnight, @reboot.
    pub schedule: String,
    pub command: String,
    #[serde(default)]
    pub description: String,
    #[serde(default = "yes")]
    pub active: bool,
}

fn yes() -> bool {
    true
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SetArgs {
    pub account: String,
    pub jobs: Vec<Job>,
    /// The account is suspended: no job runs, every one is kept commented out.
    #[serde(default)]
    pub suspended: bool,
    /// The account lives in its container: every job runs there (SHELL is the cron shell).
    #[serde(default)]
    pub container: bool,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct RemoveArgs {
    pub account: String,
}

const MONTHS: [&str; 12] = [
    "jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec",
];
const DAYS: [&str; 7] = ["sun", "mon", "tue", "wed", "thu", "fri", "sat"];

/// One value of a field: a number in range, or a name (months 1-12, days 0-6).
fn value(v: &str, lo: u32, hi: u32, names: &[&str]) -> Option<u32> {
    if !v.is_empty() && v.len() <= 2 && v.bytes().all(|c| c.is_ascii_digit()) {
        return v.parse().ok().filter(|n| (lo..=hi).contains(n));
    }
    let i = names.iter().position(|n| n.eq_ignore_ascii_case(v))? as u32;
    Some(if names.len() == 12 { i + 1 } else { i })
}

/// A crontab field as cronie reads it: a comma list of `*`, `n` or `n-m`, each with an
/// optional `/step`.
fn field(f: &str, lo: u32, hi: u32, names: &[&str]) -> bool {
    if f.is_empty() || f.len() > 128 {
        return false;
    }
    f.split(',').all(|part| {
        let (range, step) = match part.split_once('/') {
            Some((r, s)) => (r, Some(s)),
            None => (part, None),
        };
        let range_ok = if range == "*" {
            true
        } else if let Some((a, b)) = range.split_once('-') {
            matches!((value(a, lo, hi, names), value(b, lo, hi, names)), (Some(a), Some(b)) if a <= b)
        } else {
            // a single value takes no step: cronie 1.5 refuses "5/10"
            step.is_none() && value(range, lo, hi, names).is_some()
        };
        range_ok
            && step.is_none_or(|s| {
                !s.is_empty()
                    && s.len() <= 2
                    && s.bytes().all(|c| c.is_ascii_digit())
                    && s.parse::<u32>().is_ok_and(|n| (1..=hi.max(1)).contains(&n))
            })
    })
}

const SPECIALS: [&str; 8] = [
    "@reboot",
    "@yearly",
    "@annually",
    "@monthly",
    "@weekly",
    "@daily",
    "@midnight",
    "@hourly",
];

/// The schedule in the form it is written: five fields joined by one space, or a special.
pub fn schedule(s: &str) -> Option<String> {
    let f: Vec<&str> = s.split_ascii_whitespace().collect();
    if f.len() == 1 && SPECIALS.contains(&f[0]) {
        return Some(f[0].to_owned());
    }
    let ok = f.len() == 5
        && field(f[0], 0, 59, &[])
        && field(f[1], 0, 23, &[])
        && field(f[2], 1, 31, &[])
        && field(f[3], 1, 12, &MONTHS)
        && field(f[4], 0, 7, &DAYS);
    ok.then(|| f.join(" "))
}

fn one_line(s: &str) -> bool {
    !s.contains(['\n', '\r', '\0'])
}

/// The crontab text for these jobs.
/// The crontab; with `shell`, every job runs through it (an account in its container). A job
/// line always starts with its schedule, so no job can set SHELL again.
pub fn render(jobs: &[Job], suspended: bool, shell: Option<&str>) -> Result<String, OpError> {
    if jobs.len() > MAX_JOBS {
        return Err(invalid(format!("more than {MAX_JOBS} cron jobs")));
    }
    let mut out =
        String::from("# Written by AnvisPanel: changes made here are replaced.\nMAILTO=\"\"\n");
    if let Some(sh) = shell {
        out += &format!("SHELL={sh}\n");
    }
    for (i, j) in jobs.iter().enumerate() {
        let when = schedule(&j.schedule)
            .ok_or_else(|| invalid(format!("job {}: invalid schedule {:?}", i + 1, j.schedule)))?;
        let cmd = j.command.trim();
        if cmd.is_empty() || cmd.len() > MAX_COMMAND || !one_line(cmd) {
            return Err(invalid(format!(
                "job {}: the command must be one line of 1-{MAX_COMMAND} bytes",
                i + 1
            )));
        }
        let desc = j.description.trim();
        if desc.len() > MAX_DESCRIPTION || desc.chars().any(char::is_control) {
            return Err(invalid(format!(
                "job {}: the description must be one line of at most {MAX_DESCRIPTION} bytes",
                i + 1
            )));
        }
        if !desc.is_empty() {
            out += &format!("## {desc}\n");
        }
        let off = if j.active && !suspended { "" } else { "#" };
        out += &format!("{off}{when}\t{cmd}\n");
    }
    Ok(out)
}

impl<S: Sys> Ops<S> {
    fn crontab(&self, account: &str) -> PathBuf {
        PathBuf::from(&self.cfg.cron.spool).join(account)
    }

    pub(crate) fn cron_set(&self, a: SetArgs) -> OpResult {
        let u = self.must(&a.account)?;
        let shell = a.container.then_some(self.cfg.cron.shell.as_str());
        let text = render(&a.jobs, a.suspended, shell)?;
        let dir = PathBuf::from(&self.cfg.cron.spool);
        match std::fs::symlink_metadata(&dir) {
            Ok(m) if m.is_dir() => {}
            Ok(_) => return Err(failed(format!("{} is not a directory", dir.display()))),
            // as cronie makes it
            Err(_) => std::fs::DirBuilder::new()
                .mode(0o700)
                .create(&dir)
                .map_err(|e| failed(format!("{}: {e}", dir.display())))?,
        }
        // the agent's own file (root's), never the account's: cronie runs it as the
        // file's name
        // SAFETY: geteuid and getegid have no preconditions.
        let (uid, gid) = unsafe { (libc::geteuid(), libc::getegid()) };
        maps::write(
            &self.crontab(&u.name),
            text.as_bytes(),
            NewFile {
                uid,
                gid,
                mode: 0o600,
            },
        )?;
        let active = if a.suspended {
            0
        } else {
            a.jobs.iter().filter(|j| j.active).count()
        };
        Ok(json!({"jobs": a.jobs.len(), "active": active}))
    }

    pub(crate) fn cron_remove(&self, a: RemoveArgs) -> OpResult {
        // the account may be gone already: only its name is checked
        self.check_account_name(&a.account)?;
        let path = self.crontab(&a.account);
        match std::fs::symlink_metadata(&path) {
            Ok(m) if m.file_type().is_file() => std::fs::remove_file(&path)
                .map_err(|e| failed(format!("{}: {e}", path.display())))?,
            Ok(_) => return Err(failed(format!("{} is not a regular file", path.display()))),
            Err(_) => {}
        }
        Ok(json!({}))
    }
}

/// Makes `path` a link to the running agent (root's directory, 0755), so that cronie can run
/// it as a moved account's SHELL.
pub fn ensure_shell_link(path: &str) -> Result<(), String> {
    let exe = std::env::current_exe().map_err(|e| format!("cron shell: {e}"))?;
    let p = std::path::Path::new(path);
    if std::fs::read_link(p).ok().as_deref() == Some(exe.as_path()) {
        return Ok(());
    }
    if let Some(dir) = p.parent() {
        std::fs::DirBuilder::new()
            .recursive(true)
            .mode(0o755)
            .create(dir)
            .map_err(|e| format!("{}: {e}", dir.display()))?;
    }
    let tmp = p.with_extension("anvis-tmp");
    let _ = std::fs::remove_file(&tmp);
    std::os::unix::fs::symlink(&exe, &tmp)
        .and_then(|_| std::fs::rename(&tmp, p))
        .map_err(|e| format!("{path}: {e}"))
}
