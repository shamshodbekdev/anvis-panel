//! CloudLinux's per-account isolation, on a node that has it: CageFS (the account sees its
//! own file system only) and the LVE limits of its plan (CPU, memory, entry and all
//! processes, I/O). On a node without CloudLinux the operation changes nothing and says so;
//! accounts there are limited by their containers.

use crate::ops::Ops;
use crate::proto::OpResult;
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;
use std::path::Path;

#[derive(Clone, Debug)]
pub struct LveConfig {
    pub lvectl: String,
    pub cagefsctl: String,
    /// CageFS's per-account state: `<root>/<NN>/<name>` and `<name>.lock`, which
    /// `cagefsctl --disable` leaves behind.
    pub cagefs_root: String,
}

impl Default for LveConfig {
    fn default() -> Self {
        LveConfig {
            lvectl: "/usr/sbin/lvectl".into(),
            cagefsctl: "/usr/sbin/cagefsctl".into(),
            cagefs_root: "/var/cagefs".into(),
        }
    }
}

/// Limits of one account; 0 = the node's default for that limit.
#[derive(Deserialize)]
pub(crate) struct LveArgs {
    name: String,
    /// The account is being deleted: its limits and its CageFS go back to the defaults.
    #[serde(default)]
    remove: bool,
    #[serde(default)]
    cagefs: bool,
    /// Percent of one core.
    #[serde(default)]
    speed: u32,
    #[serde(default)]
    pmem_mb: u32,
    #[serde(default)]
    ep: u32,
    #[serde(default)]
    nproc: u32,
    /// KB/s.
    #[serde(default)]
    io_kb: u32,
    #[serde(default)]
    iops: u32,
}

impl<S: Sys> Ops<S> {
    pub(crate) fn lve_apply(&self, a: LveArgs) -> OpResult {
        self.must(&a.name)?;
        let lve = Path::new(&self.cfg.lve.lvectl).exists();
        let cage = Path::new(&self.cfg.lve.cagefsctl).exists();
        if a.remove {
            if cage {
                let _ = self
                    .sys
                    .run(&[&self.cfg.lve.cagefsctl, "--disable", &a.name], None);
            }
            self.cagefs_leftovers(&a.name);
            if lve {
                let _ = self
                    .sys
                    .run(&[&self.cfg.lve.lvectl, "delete-user", &a.name], None);
            }
            return Ok(json!({"lve": lve, "cagefs": cage}));
        }
        if cage {
            let flag = if a.cagefs { "--enable" } else { "--disable" };
            self.sys
                .run(&[&self.cfg.lve.cagefsctl, flag, &a.name], None)?;
        }
        if lve {
            let mut set: Vec<String> = Vec::new();
            for (key, n, unit) in [
                ("--speed", a.speed, "%"),
                ("--pmem", a.pmem_mb, "M"),
                ("--maxEntryProcs", a.ep, ""),
                ("--nproc", a.nproc, ""),
                ("--io", a.io_kb, ""),
                ("--iops", a.iops, ""),
            ] {
                if n > 0 {
                    set.push(format!("{key}={n}{unit}"));
                }
            }
            // set-user only: resetting first (delete-user, --default) would end the account's
            // LVE and the processes in it; a limit left out keeps its current value
            if !set.is_empty() {
                let mut argv: Vec<&str> = vec![&self.cfg.lve.lvectl, "set-user", &a.name];
                argv.extend(set.iter().map(String::as_str));
                argv.push("--save-username");
                self.sys.run(&argv, None)?;
            }
        }
        Ok(json!({"lve": lve, "cagefs": cage}))
    }
}

impl<S: Sys> Ops<S> {
    /// Removes what CageFS keeps of a deleted account in every `<root>/<NN>/`: its lock
    /// file and its directory. A symbolic link is removed as a link, never followed; the
    /// name was checked by the caller (`must`), so it is one path component.
    pub(crate) fn cagefs_leftovers(&self, name: &str) {
        let Ok(shards) = std::fs::read_dir(&self.cfg.lve.cagefs_root) else {
            return;
        };
        for shard in shards.flatten() {
            let dir = shard.path();
            if !shard.file_type().map(|t| t.is_dir()).unwrap_or(false) {
                continue;
            }
            let lock = dir.join(format!("{name}.lock"));
            if lock.symlink_metadata().is_ok() {
                let _ = std::fs::remove_file(&lock);
            }
            let own = dir.join(name);
            match own.symlink_metadata() {
                Ok(m) if m.is_dir() => {
                    let _ = std::fs::remove_dir_all(&own);
                }
                Ok(_) => {
                    let _ = std::fs::remove_file(&own);
                }
                Err(_) => {}
            }
        }
    }
}
