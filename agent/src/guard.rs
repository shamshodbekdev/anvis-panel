//! AnvisGuard, observe mode: what each account's processes use right now, read from
//! /proc (works on any kernel, CloudLinux's included). Nothing is limited here; the
//! panel samples this every minute and compares it with the account's plan.

use crate::ops::Ops;
use crate::proto::OpResult;
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::{Map, json};

/// One process's counters.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ProcSample {
    pub uid: u32,
    pub rss_kb: u64,
    /// user + system CPU time, in clock ticks
    pub ticks: u64,
    pub read_bytes: u64,
    pub write_bytes: u64,
}

/// Parses /proc/<pid>/stat (utime and stime: fields 14 and 15; the command name, in
/// parentheses, may hold spaces), /proc/<pid>/status (real uid, VmRSS) and
/// /proc/<pid>/io (storage reads and writes).
pub fn parse_proc(stat: &str, status: &str, io: &str) -> Option<ProcSample> {
    let after = &stat[stat.rfind(')')? + 1..];
    let f: Vec<&str> = after.split_whitespace().collect();
    let ticks = f.get(11)?.parse::<u64>().ok()? + f.get(12)?.parse::<u64>().ok()?;
    let mut s = ProcSample {
        ticks,
        ..Default::default()
    };
    let mut uid = None;
    for l in status.lines() {
        if let Some(v) = l.strip_prefix("Uid:") {
            uid = v.split_whitespace().next()?.parse().ok();
        } else if let Some(v) = l.strip_prefix("VmRSS:") {
            s.rss_kb = v.split_whitespace().next()?.parse().unwrap_or(0);
        }
    }
    s.uid = uid?;
    for l in io.lines() {
        if let Some(v) = l.strip_prefix("read_bytes:") {
            s.read_bytes = v.trim().parse().unwrap_or(0);
        } else if let Some(v) = l.strip_prefix("write_bytes:") {
            s.write_bytes = v.trim().parse().unwrap_or(0);
        }
    }
    Some(s)
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct UsageArgs {
    pub accounts: Vec<String>,
}

impl<S: Sys> Ops<S> {
    /// guard.usage: per account, its processes, resident memory, CPU ticks and storage
    /// bytes so far. Names that are not hosting accounts are listed as missing.
    pub(crate) fn guard_usage(&self, a: UsageArgs) -> OpResult {
        let mut uids = std::collections::BTreeMap::new();
        let mut missing = Vec::new();
        for name in a.accounts {
            match self.managed(&name) {
                Ok(Some(u)) => {
                    uids.insert(u.uid, name);
                }
                _ => missing.push(name),
            }
        }
        let mut sums: std::collections::BTreeMap<&str, [u64; 5]> =
            uids.values().map(|n| (n.as_str(), [0; 5])).collect();
        for p in self.sys.processes() {
            if let Some(name) = uids.get(&p.uid)
                && let Some(t) = sums.get_mut(name.as_str())
            {
                t[0] += 1;
                t[1] += p.rss_kb;
                t[2] += p.ticks;
                t[3] += p.read_bytes;
                t[4] += p.write_bytes;
            }
        }
        let mut out = Map::new();
        for (name, t) in sums {
            out.insert(
                name.to_string(),
                json!({"procs": t[0], "rss_kb": t[1], "ticks": t[2], "read_bytes": t[3], "write_bytes": t[4]}),
            );
        }
        Ok(json!({"clk_tck": self.sys.clock_ticks(), "accounts": out, "missing": missing}))
    }
}
