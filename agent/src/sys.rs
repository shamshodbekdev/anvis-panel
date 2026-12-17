//! The agent's only way to touch the system. Operations are written against the `Sys`
//! trait so that every rule in `ops` is tested without root, with a fake that records
//! what would have run.

use crate::proto::{OpError, failed};
use std::io::Write;
use std::path::Path;
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

/// A line of the system's account database (/etc/passwd + /etc/shadow).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct User {
    pub name: String,
    pub uid: u32,
    pub gid: u32,
    pub home: String,
    pub shell: String,
}

pub trait Sys: Send + Sync {
    /// Runs a program (absolute path, argument vector — never a shell) and returns stdout.
    fn run(&self, argv: &[&str], stdin: Option<&[u8]>) -> Result<String, OpError>;
    fn user(&self, name: &str) -> Option<User>;
    fn group_exists(&self, name: &str) -> bool;
    /// The password hash from the shadow file ("" when the account has none).
    fn shadow_hash(&self, name: &str) -> Option<String>;
    /// Ownership without following symlinks.
    fn lchown(&self, path: &Path, uid: u32, gid: u32) -> Result<(), OpError>;
    /// Numeric id of a user or group name (for the web server's user and group).
    fn uid_of(&self, name: &str) -> Option<u32>;
    fn gid_of(&self, name: &str) -> Option<u32>;
    /// Child processes (pid, command line) of the process whose pid is in `pidfile`
    /// (None if it is not running).
    fn children(&self, pidfile: &str) -> Option<Vec<(u32, String)>>;
    /// Runs a file-manager job (crate::files) as the account: uid, gid and supplementary
    /// groups dropped to the account's, `input` as its stdin, `output` as its stdout.
    fn file_helper(
        &self,
        u: &User,
        job: &str,
        input: Option<std::fs::File>,
        output: Option<std::fs::File>,
    ) -> Result<serde_json::Value, OpError>;
    /// Every process's counters (AnvisGuard's observe mode).
    fn processes(&self) -> Vec<crate::guard::ProcSample>;
    /// Clock ticks per second (the unit of CPU time in /proc).
    fn clock_ticks(&self) -> u64;
}

/// The real system.
pub struct RealSys {
    pub passwd: String,
    pub shadow: String,
    pub group: String,
    pub timeout: Duration,
}

impl Default for RealSys {
    fn default() -> Self {
        RealSys {
            passwd: "/etc/passwd".into(),
            shadow: "/etc/shadow".into(),
            group: "/etc/group".into(),
            timeout: Duration::from_secs(120),
        }
    }
}

fn fields(file: &str, name: &str) -> Option<Vec<String>> {
    let data = std::fs::read_to_string(file).ok()?;
    data.lines()
        .map(|l| l.split(':').map(str::to_owned).collect::<Vec<_>>())
        .find(|f| f.first().map(String::as_str) == Some(name))
}

impl Sys for RealSys {
    fn run(&self, argv: &[&str], stdin: Option<&[u8]>) -> Result<String, OpError> {
        let (prog, rest) = argv.split_first().ok_or_else(|| failed("empty command"))?;
        let mut child = Command::new(prog)
            .args(rest)
            .env_clear()
            .env("PATH", "/usr/sbin:/usr/bin:/sbin:/bin")
            .env("LC_ALL", "C")
            .stdin(if stdin.is_some() {
                Stdio::piped()
            } else {
                Stdio::null()
            })
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| failed(format!("{prog}: {e}")))?;
        if let (Some(data), Some(mut pipe)) = (stdin, child.stdin.take()) {
            pipe.write_all(data)
                .map_err(|e| failed(format!("{prog}: stdin: {e}")))?;
        }
        let deadline = Instant::now() + self.timeout;
        loop {
            match child.try_wait() {
                Ok(Some(_)) => break,
                Ok(None) if Instant::now() < deadline => {
                    std::thread::sleep(Duration::from_millis(5))
                }
                Ok(None) => {
                    let _ = child.kill();
                    let _ = child.wait();
                    return Err(failed(format!("{prog}: timed out")));
                }
                Err(e) => return Err(failed(format!("{prog}: {e}"))),
            }
        }
        let out = child
            .wait_with_output()
            .map_err(|e| failed(format!("{prog}: {e}")))?;
        if !out.status.success() {
            let err = String::from_utf8_lossy(&out.stderr);
            return Err(failed(format!(
                "{prog} exited with {}: {}",
                out.status,
                err.trim()
            )));
        }
        Ok(String::from_utf8_lossy(&out.stdout).into_owned())
    }

    fn user(&self, name: &str) -> Option<User> {
        let f = fields(&self.passwd, name)?;
        if f.len() < 7 {
            return None;
        }
        Some(User {
            name: f[0].clone(),
            uid: f[2].parse().ok()?,
            gid: f[3].parse().ok()?,
            home: f[5].clone(),
            shell: f[6].clone(),
        })
    }

    fn group_exists(&self, name: &str) -> bool {
        fields(&self.group, name).is_some()
    }

    fn shadow_hash(&self, name: &str) -> Option<String> {
        fields(&self.shadow, name).and_then(|f| f.get(1).cloned())
    }

    fn lchown(&self, path: &Path, uid: u32, gid: u32) -> Result<(), OpError> {
        std::os::unix::fs::lchown(path, Some(uid), Some(gid))
            .map_err(|e| failed(format!("chown {}: {e}", path.display())))
    }

    fn uid_of(&self, name: &str) -> Option<u32> {
        self.user(name).map(|u| u.uid)
    }

    fn processes(&self) -> Vec<crate::guard::ProcSample> {
        let Ok(dir) = std::fs::read_dir("/proc") else {
            return Vec::new();
        };
        dir.flatten()
            .filter(|e| {
                e.file_name()
                    .to_string_lossy()
                    .bytes()
                    .all(|b| b.is_ascii_digit())
            })
            .filter_map(|e| {
                let p = e.path();
                // a process that ends while it is read is simply skipped
                let stat = std::fs::read_to_string(p.join("stat")).ok()?;
                let status = std::fs::read_to_string(p.join("status")).ok()?;
                let io = std::fs::read_to_string(p.join("io")).unwrap_or_default();
                crate::guard::parse_proc(&stat, &status, &io)
            })
            .collect()
    }

    fn clock_ticks(&self) -> u64 {
        // SAFETY: sysconf only reads a system constant
        let n = unsafe { libc::sysconf(libc::_SC_CLK_TCK) };
        if n > 0 { n as u64 } else { 100 }
    }

    fn children(&self, pidfile: &str) -> Option<Vec<(u32, String)>> {
        let parent: u32 = std::fs::read_to_string(pidfile).ok()?.trim().parse().ok()?;
        if !Path::new(&format!("/proc/{parent}")).exists() {
            return None;
        }
        let mut out = Vec::new();
        for e in std::fs::read_dir("/proc").ok()?.flatten() {
            let Some(pid) = e.file_name().to_str().and_then(|n| n.parse::<u32>().ok()) else {
                continue;
            };
            // /proc/<pid>/stat: "pid (comm) state ppid ..."; comm may contain spaces
            if let Ok(stat) = std::fs::read_to_string(e.path().join("stat"))
                && let Some(rest) = stat.rsplit_once(')').map(|(_, r)| r)
                && rest
                    .split_whitespace()
                    .nth(1)
                    .and_then(|p| p.parse::<u32>().ok())
                    == Some(parent)
            {
                let cmd = std::fs::read(e.path().join("cmdline")).unwrap_or_default();
                let cmd = String::from_utf8_lossy(&cmd).replace('\0', " ");
                out.push((pid, cmd.trim().to_string()));
            }
        }
        Some(out)
    }

    fn gid_of(&self, name: &str) -> Option<u32> {
        fields(&self.group, name).and_then(|f| f.get(2)?.parse().ok())
    }

    fn file_helper(
        &self,
        u: &User,
        job: &str,
        input: Option<std::fs::File>,
        output: Option<std::fs::File>,
    ) -> Result<serde_json::Value, OpError> {
        use std::os::unix::process::CommandExt;
        if u.uid == 0 || u.gid == 0 {
            return Err(failed("the file helper never runs as root"));
        }
        let groups = self.groups_of(&u.name, u.gid);
        if groups.contains(&0) {
            return Err(failed("the file helper never runs with the root group"));
        }
        let (uid, gid) = (u.uid, u.gid);
        let mut cmd = Command::new("/proc/self/exe");
        cmd.arg("file-helper")
            .env_clear()
            .env("PATH", "/usr/bin:/bin")
            .env("LC_ALL", "C")
            .env("ANVIS_FILE_JOB", job)
            .stdin(input.map_or_else(Stdio::null, Stdio::from))
            .stdout(output.map_or_else(Stdio::null, Stdio::from))
            .stderr(Stdio::piped());
        // SAFETY: between fork and exec only async-signal-safe calls (setgroups, setgid,
        // setuid), on values computed before the fork.
        unsafe {
            cmd.pre_exec(move || {
                if libc::setgroups(groups.len(), groups.as_ptr()) != 0
                    || libc::setgid(gid) != 0
                    || libc::setuid(uid) != 0
                {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }
        let mut child = cmd
            .spawn()
            .map_err(|e| failed(format!("file helper: {e}")))?;
        let deadline = Instant::now() + FILE_TIMEOUT;
        loop {
            match child.try_wait() {
                Ok(Some(_)) => break,
                Ok(None) if Instant::now() < deadline => {
                    std::thread::sleep(Duration::from_millis(5))
                }
                Ok(None) => {
                    let _ = child.kill();
                    let _ = child.wait();
                    return Err(failed("file helper: timed out"));
                }
                Err(e) => return Err(failed(format!("file helper: {e}"))),
            }
        }
        let out = child
            .wait_with_output()
            .map_err(|e| failed(format!("file helper: {e}")))?;
        crate::files::answer(&String::from_utf8_lossy(&out.stderr))
    }
}

/// How long one file-manager job may take (a large archive, a slow disk).
const FILE_TIMEOUT: Duration = Duration::from_secs(600);

impl RealSys {
    /// The account's groups: its own and every group that lists it as a member.
    fn groups_of(&self, name: &str, gid: u32) -> Vec<libc::gid_t> {
        let mut out = vec![gid];
        if let Ok(s) = std::fs::read_to_string(&self.group) {
            for l in s.lines() {
                let f: Vec<&str> = l.split(':').collect();
                if f.len() >= 4
                    && f[3].split(',').any(|m| m == name)
                    && let Ok(g) = f[2].parse::<u32>()
                    && !out.contains(&g)
                {
                    out.push(g);
                }
            }
        }
        out
    }
}
