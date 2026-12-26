//! An account's container (docs/HOSTING-CONTAINERS.md): everything the account runs — PHP-FPM,
//! its apps and bots, cron, its SSH sessions — in one container of the `anvis-runtime` image,
//! as the account's UID, without capabilities, with a read-only root and the plan's limits.
//! Only the account's home is mounted (at the same path), plus the database sockets and the
//! mail gate.
//!
//! `container.ensure` makes it or brings it in line: limits Docker can change on a running
//! container (CPU, memory, processes) change in place; anything else (image, mounts, IO
//! limits) re-creates it. `container.remove` takes it away; the home is never touched.

use crate::ops::Ops;
use crate::proto::{Code, OpError, OpResult, failed, invalid};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::{Value, json};

#[derive(Clone, Debug)]
pub struct ContainerConfig {
    pub docker: String,
    /// The runtime image, by tag or digest.
    pub image: String,
    /// A bridge without traffic between its containers (made when missing).
    pub network: String,
    /// The network's bridge interface, named so deploy/firewall/anvis-firewall can match it.
    pub bridge: String,
    /// The block device whose IO is limited (the disk holding the homes), e.g. /dev/vda.
    /// Empty: no IO limit.
    pub io_device: String,
    /// The database servers' socket directories, mounted read-only.
    pub sockets: Vec<String>,
    /// Size of the private /tmp, MB (counts in the memory limit).
    pub tmp_mb: u32,
    /// <state_dir>/<account>/apps.json: what anvis-init runs (root's, mounted read-only).
    pub state_dir: String,
    /// The mail gate's directory on the host (agent/src/mailgate.rs), mounted read-only at
    /// /run/anvis-mail where the image's sendmail knocks. Empty: none.
    pub mail_dir: String,
    /// LXCFS's mount: when <lxcfs>/proc/meminfo is there, /proc's memory, CPU time, uptime and
    /// load files in the container come from it, so they show the account's limits and not the
    /// server's. Empty: none.
    pub lxcfs: String,
    /// The server's /proc/cpuinfo, from which each container gets one of its own: as many
    /// processors as its CPU limit, without the hypervisor flag or the virtual model's name.
    pub host_cpuinfo: String,
    /// sysfs directories covered by an empty tmpfs in the container (those the server has):
    /// the machine's firmware identity, its disks and its virtual devices are not the
    /// account's to read.
    pub masked: Vec<String>,
}

impl Default for ContainerConfig {
    fn default() -> Self {
        ContainerConfig {
            docker: "/usr/bin/docker".into(),
            image: "anvis-runtime:latest".into(),
            network: "anvis-hosting".into(),
            bridge: "anvis0".into(),
            io_device: String::new(),
            sockets: vec!["/var/lib/mysql".into(), "/run/postgresql".into()],
            tmp_mb: 256,
            state_dir: "/var/lib/anvis/accounts".into(),
            mail_dir: String::new(),
            lxcfs: "/var/lib/lxcfs".into(),
            host_cpuinfo: "/proc/cpuinfo".into(),
            masked: [
                "/sys/devices/virtual/dmi",
                "/sys/hypervisor",
                "/sys/block",
                "/sys/class/block",
                "/sys/bus/virtio",
                "/sys/bus/pci",
                "/sys/devices/pci0000:00",
            ]
            .map(String::from)
            .to_vec(),
        }
    }
}

#[derive(Deserialize, Debug)]
#[serde(deny_unknown_fields)]
pub struct Limits {
    /// CPU in percent of one core (LVE's SPEED: 100 = one core).
    pub cpu: u32,
    pub memory_mb: u32,
    /// Disk IO per direction, KB/s; 0 = none.
    #[serde(default)]
    pub io_kbps: u32,
    pub nproc: u32,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct EnsureArgs {
    pub account: String,
    pub limits: Limits,
    /// A suspended account's container is stopped (kept, to start again on resume).
    #[serde(default)]
    pub suspended: bool,
}

const PHP: [&str; 7] = ["7.4", "8.0", "8.1", "8.2", "8.3", "8.4", "8.5"];
const PYTHON: [&str; 4] = ["3.9", "3.11", "3.12", "3.14"];
const NODE: [&str; 4] = ["18", "20", "22", "24"];
pub const MAX_APPS: usize = 50;

#[derive(Deserialize, Debug)]
#[serde(deny_unknown_fields)]
pub struct App {
    pub name: String,
    /// Run by bash in `cwd` (inside the home); the program must stay in the foreground.
    pub command: String,
    #[serde(default)]
    pub cwd: String,
    #[serde(default)]
    pub python: Option<String>,
    #[serde(default)]
    pub node: Option<String>,
    #[serde(default)]
    pub env: std::collections::BTreeMap<String, String>,
    /// Listens on ~/.anvis/run/<name>.sock (ANVIS_SOCKET) for a site.
    #[serde(default)]
    pub socket: bool,
    #[serde(default = "yes")]
    pub enabled: bool,
}

fn yes() -> bool {
    true
}

#[derive(Deserialize, Debug)]
#[serde(deny_unknown_fields)]
pub struct Redis {
    pub enabled: bool,
    #[serde(default = "redis_mb")]
    pub maxmemory_mb: u32,
}

fn redis_mb() -> u32 {
    64
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct AppsArgs {
    pub account: String,
    /// PHP versions the account's sites use: an FPM master each.
    #[serde(default)]
    pub php: Vec<String>,
    /// The plan's entry processes: FPM children per version.
    #[serde(default = "children")]
    pub php_max_children: u32,
    #[serde(default)]
    pub apps: Vec<App>,
    #[serde(default)]
    pub redis: Option<Redis>,
}

fn children() -> u32 {
    8
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct RestartArgs {
    pub account: String,
    pub name: String,
}

pub fn valid_app_name(n: &str) -> bool {
    !n.is_empty()
        && n.len() <= 40
        && n.bytes()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'-' || c == b'_')
        && n.as_bytes()[0].is_ascii_alphanumeric()
        && !n.starts_with("php")
        && n != "redis"
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct AccountArgs {
    pub account: String,
}

pub fn name_of(account: &str) -> String {
    format!("anvis-{account}")
}

impl Limits {
    fn check(&self) -> Result<(), OpError> {
        if !(10..=6400).contains(&self.cpu) {
            return Err(invalid("limits.cpu: 10-6400 (percent of one core)"));
        }
        if !(64..=262_144).contains(&self.memory_mb) {
            return Err(invalid("limits.memory_mb: 64-262144"));
        }
        if !(10..=100_000).contains(&self.nproc) {
            return Err(invalid("limits.nproc: 10-100000"));
        }
        if self.io_kbps > 10_000_000 {
            return Err(invalid("limits.io_kbps: at most 10000000"));
        }
        Ok(())
    }
    fn cpus(&self) -> String {
        format!("{}.{:02}", self.cpu / 100, self.cpu % 100)
    }
}

impl<S: Sys> Ops<S> {
    fn docker(&self, args: &[&str]) -> Result<String, OpError> {
        let mut argv = vec![self.cfg.container.docker.as_str()];
        argv.extend_from_slice(args);
        self.sys.run(&argv, None)
    }

    /// The container's labels anvis.fixed and anvis.limits, or None when there is none.
    pub(crate) fn container_state(
        &self,
        name: &str,
    ) -> Result<Option<(String, String, bool)>, OpError> {
        match self.docker(&[
            "inspect",
            "--type",
            "container",
            "--format",
            "{{index .Config.Labels \"anvis.fixed\"}} {{index .Config.Labels \"anvis.limits\"}} {{.State.Running}}",
            name,
        ]) {
            Ok(out) => {
                let mut f = out.split_whitespace();
                let fixed = f.next().unwrap_or_default().to_string();
                let limits = f.next().unwrap_or_default().to_string();
                let running = f.next() == Some("true");
                Ok(Some((fixed, limits, running)))
            }
            Err(e) if e.message.contains("No such") => Ok(None),
            Err(e) => Err(e),
        }
    }

    fn ensure_network(&self) -> Result<(), OpError> {
        let net = self.cfg.container.network.as_str();
        let bridge = format!(
            "com.docker.network.bridge.name={}",
            self.cfg.container.bridge
        );
        if self
            .docker(&["network", "inspect", "--format", "{{.Name}}", net])
            .is_ok()
        {
            return Ok(());
        }
        self.docker(&[
            "network",
            "create",
            "--driver",
            "bridge",
            "--opt",
            "com.docker.network.bridge.enable_icc=false",
            "--opt",
            &bridge,
            "--label",
            "anvis.network=hosting",
            net,
        ])
        .map(|_| ())
    }

    pub(crate) fn container_ensure(&self, a: EnsureArgs) -> OpResult {
        let u = self.must(&a.account)?;
        a.limits.check()?;
        let c = &self.cfg.container;
        let name = name_of(&u.name);
        let home = self.home_of(&u.name);
        let home = home.to_string_lossy();
        let mem = format!("{}m", a.limits.memory_mb);
        let cpus = a.limits.cpus();
        let pids = a.limits.nproc.to_string();
        // what only a new container can change, and what an update can
        let mut fixed: Vec<String> = vec![
            format!("--user={}:{}", u.uid, u.gid),
            format!("--hostname={}", u.name),
            "--read-only".into(),
            format!(
                "--tmpfs=/tmp:size={}m,mode=1777,exec,nosuid,nodev",
                c.tmp_mb
            ),
            "--cap-drop=ALL".into(),
            "--security-opt=no-new-privileges".into(),
            format!("--network={}", c.network),
            format!("--env=HOME={home}"),
            format!("--env=USER={}", u.name),
            format!("--workdir={home}"),
            format!("--volume={home}:{home}"),
            "--restart=unless-stopped".into(),
            "--log-driver=local".into(),
            "--log-opt=max-size=5m".into(),
            "--ulimit=nofile=4096:8192".into(),
        ];
        for s in &c.sockets {
            fixed.push(format!("--volume={s}:{s}:ro"));
        }
        if !c.mail_dir.is_empty() {
            fixed.push(format!(
                "--volume={}:{}:ro",
                c.mail_dir,
                crate::mailgate::DIR
            ));
        }
        let state = self.account_state_dir(&u.name)?;
        fixed.push(format!(
            "--volume={}:/etc/anvis/account:ro",
            state.display()
        ));
        // the container knows the account by name (prompts, id, ls -l), and no one else
        let home = self.home_of(&u.name);
        write_file(
            &state.join("passwd"),
            format!(
                "root:x:0:0:root:/root:/sbin/nologin\n{n}:x:{}:{}::{}:/bin/bash\n",
                u.uid,
                u.gid,
                home.display(),
                n = u.name
            )
            .as_bytes(),
        )?;
        write_file(
            &state.join("group"),
            format!("root:x:0:\n{}:x:{}:\n", u.name, u.gid).as_bytes(),
        )?;
        for f in ["passwd", "group"] {
            fixed.push(format!("--volume={}:/etc/{f}:ro", state.join(f).display()));
        }
        fixed.extend(self.private_view(&state, &a.limits)?);
        if a.limits.io_kbps > 0 && !c.io_device.is_empty() {
            fixed.push(format!(
                "--device-read-bps={}:{}kb",
                c.io_device, a.limits.io_kbps
            ));
            fixed.push(format!(
                "--device-write-bps={}:{}kb",
                c.io_device, a.limits.io_kbps
            ));
        }
        let fixed_sum = digest(&[&fixed.join("\n"), &c.image]);
        let limits_sum = digest(&[&cpus, &mem, &pids]);

        let current = self.container_state(&name)?;
        let action = match &current {
            Some((f, _, _)) if *f != fixed_sum => {
                self.docker(&["rm", "--force", &name])?;
                "recreated"
            }
            Some((_, l, _)) if *l != limits_sum => {
                self.docker(&[
                    "update",
                    "--cpus",
                    &cpus,
                    "--memory",
                    &mem,
                    "--memory-swap",
                    &mem,
                    "--pids-limit",
                    &pids,
                    &name,
                ])?;
                "updated"
            }
            Some(_) => "unchanged",
            None => "created",
        };
        if action == "created" || action == "recreated" {
            self.ensure_network()?;
            let labels = [
                format!("--label=anvis.account={}", u.name),
                format!("--label=anvis.fixed={fixed_sum}"),
                format!("--label=anvis.limits={limits_sum}"),
            ];
            let mut argv: Vec<String> = vec!["run".into(), "--detach".into()];
            argv.push(format!("--name={name}"));
            argv.extend(fixed.iter().cloned());
            argv.extend(labels);
            argv.push(format!("--cpus={cpus}"));
            argv.push(format!("--memory={mem}"));
            argv.push(format!("--memory-swap={mem}"));
            argv.push(format!("--pids-limit={pids}"));
            if a.suspended {
                // made, not started
                argv[0] = "create".into();
                argv.remove(1);
            }
            argv.push(c.image.clone());
            let refs: Vec<&str> = argv.iter().map(String::as_str).collect();
            self.docker(&refs)?;
        } else {
            let running = current.map(|s| s.2).unwrap_or(false);
            if a.suspended && running {
                self.docker(&["stop", "--time", "10", &name])?;
            } else if !a.suspended && !running {
                self.docker(&["start", &name])?;
            }
        }
        // labels cannot change on a container: after an update the old limits stay in the
        // label, and each ensure updates again (the same values: no effect)
        Ok(json!({"container": name, "action": action}))
    }

    /// <state_dir>/<account>, root's, 0755 (the account reads its apps.json, cannot change it).
    fn account_state_dir(&self, account: &str) -> Result<std::path::PathBuf, OpError> {
        use std::os::unix::fs::DirBuilderExt;
        let base = std::path::PathBuf::from(&self.cfg.container.state_dir);
        let dir = base.join(account);
        std::fs::DirBuilder::new()
            .recursive(true)
            .mode(0o755)
            .create(&dir)
            .map_err(|e| failed(format!("{}: {e}", dir.display())))?;
        Ok(dir)
    }

    /// What anvis-init runs in the account's container: PHP-FPM versions, apps, Redis.
    pub(crate) fn container_apps(&self, a: AppsArgs) -> OpResult {
        let u = self.must(&a.account)?;
        let home = self.home_of(&u.name);
        let home_s = home.to_string_lossy().to_string();
        let mut php = Vec::new();
        for v in &a.php {
            if !PHP.contains(&v.as_str()) {
                return Err(invalid(format!(
                    "php: no version {v} (have {})",
                    PHP.join(", ")
                )));
            }
            if !php.contains(v) {
                php.push(v.clone());
            }
        }
        if !(1..=500).contains(&a.php_max_children) {
            return Err(invalid("php_max_children: 1-500"));
        }
        if a.apps.len() > MAX_APPS {
            return Err(invalid(format!("apps: at most {MAX_APPS}")));
        }
        let mut apps = Vec::new();
        let mut names = std::collections::BTreeSet::new();
        for app in &a.apps {
            let n = &app.name;
            if !valid_app_name(n) {
                return Err(invalid(format!(
                    "app name {n:?}: a-z, 0-9, - and _, at most 40, not php… or redis"
                )));
            }
            if !names.insert(n.clone()) {
                return Err(invalid(format!("app {n}: twice")));
            }
            if app.command.trim().is_empty()
                || app.command.len() > 4096
                || app.command.contains(['\n', '\0'])
            {
                return Err(invalid(format!("app {n}: command: one line, at most 4096")));
            }
            let cwd = if app.cwd.is_empty() {
                home_s.clone()
            } else {
                let p = std::path::Path::new(&app.cwd);
                if !p.is_absolute()
                    || p.components().any(|c| c == std::path::Component::ParentDir)
                    || !p.starts_with(&home)
                {
                    return Err(invalid(format!("app {n}: cwd: a folder in the home")));
                }
                app.cwd.clone()
            };
            if let Some(v) = &app.python
                && !PYTHON.contains(&v.as_str())
            {
                return Err(invalid(format!(
                    "app {n}: no Python {v} (have {})",
                    PYTHON.join(", ")
                )));
            }
            if let Some(v) = &app.node
                && !NODE.contains(&v.as_str())
            {
                return Err(invalid(format!(
                    "app {n}: no Node.js {v} (have {})",
                    NODE.join(", ")
                )));
            }
            for (k, v) in &app.env {
                let ok = !k.is_empty()
                    && k.len() <= 128
                    && k.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'_')
                    && !k.as_bytes()[0].is_ascii_digit()
                    && v.len() <= 8192
                    && !v.contains('\0');
                if !ok {
                    return Err(invalid(format!("app {n}: env {k:?}")));
                }
            }
            apps.push(
                json!({"name": n, "command": app.command, "cwd": cwd, "python": app.python,
                "node": app.node, "env": app.env, "socket": app.socket, "enabled": app.enabled}),
            );
        }
        let redis = match &a.redis {
            Some(r) if !(8..=4096).contains(&r.maxmemory_mb) => {
                return Err(invalid("redis.maxmemory_mb: 8-4096"));
            }
            Some(r) => json!({"enabled": r.enabled, "maxmemory_mb": r.maxmemory_mb}),
            None => json!({"enabled": false}),
        };
        let doc = json!({"php": php, "php_max_children": a.php_max_children, "apps": apps, "redis": redis});
        let dir = self.account_state_dir(&u.name)?;
        write_file(&dir.join("apps.json"), format!("{doc:#}\n").as_bytes())?;
        // a running container reads it again now; a stopped one at its start
        let name = name_of(&u.name);
        let reloaded = match self.container_state(&name) {
            Ok(Some((_, _, true))) => self.ctl(&u, &name, &["reload"]).is_ok(),
            _ => false,
        };
        Ok(json!({"apps": apps.len(), "php": php, "reloaded": reloaded}))
    }

    fn ctl(&self, u: &crate::sys::User, name: &str, words: &[&str]) -> Result<String, OpError> {
        let user = format!("{}:{}", u.uid, u.gid);
        let mut argv = vec![
            "exec",
            "--user",
            &user,
            name,
            "/usr/local/bin/anvis-init",
            "ctl",
        ];
        argv.extend_from_slice(words);
        self.docker(&argv)
    }

    pub(crate) fn container_app_restart(&self, a: RestartArgs) -> OpResult {
        let u = self.must(&a.account)?;
        if !(valid_app_name(&a.name) || a.name.starts_with("php") || a.name == "redis")
            || a.name.len() > 40
        {
            return Err(invalid("name: an app, php<ver> or redis"));
        }
        let name = name_of(&u.name);
        match self.ctl(&u, &name, &["restart", &a.name]) {
            Ok(_) => Ok(json!({"restarted": a.name})),
            Err(e) if e.message.contains("no such program") => Err(OpError::new(
                Code::NotFound,
                format!("no program {} runs", a.name),
            )),
            Err(e) => Err(e),
        }
    }

    /// The end of an app's log (at most 64 KiB), read as the account inside its container:
    /// whatever the account made of its log (a link to elsewhere), it reads only what it may.
    pub(crate) fn container_app_log(&self, a: RestartArgs) -> OpResult {
        let u = self.must(&a.account)?;
        if !(valid_app_name(&a.name) || a.name.starts_with("php") || a.name == "redis")
            || a.name.len() > 40
        {
            return Err(invalid("name: an app, php<ver> or redis"));
        }
        let name = name_of(&u.name);
        if !matches!(self.container_state(&name)?, Some((_, _, true))) {
            return Err(OpError::new(
                Code::Refused,
                "the account's container is not running",
            ));
        }
        let path = self
            .home_of(&u.name)
            .join("logs/apps")
            .join(format!("{}.log", a.name));
        let path = path.to_string_lossy();
        let user = format!("{}:{}", u.uid, u.gid);
        let script = "[ -f \"$1\" ] || exit 0; tail -c 65536 -- \"$1\"";
        let text = self.docker(&[
            "exec", "--user", &user, &name, "/bin/sh", "-c", script, "sh", &path,
        ])?;
        Ok(json!({"name": a.name, "text": text}))
    }

    /// What runs in the container (anvis-init's status).
    pub(crate) fn container_apps_status(&self, a: AccountArgs) -> OpResult {
        let u = self.must(&a.account)?;
        let out = self.ctl(&u, &name_of(&u.name), &["status"])?;
        serde_json::from_str(&out).map_err(|e| failed(format!("anvis-init status: {e}")))
    }

    pub(crate) fn container_remove(&self, a: AccountArgs) -> OpResult {
        self.check_account_name(&a.account)?;
        let name = name_of(&a.account);
        match self.docker(&["rm", "--force", &name]) {
            Ok(_) => Ok(json!({"removed": true})),
            Err(e) if e.message.contains("No such") => Ok(json!({"removed": false})),
            Err(e) => Err(e),
        }
    }

    /// Whether it runs, and what it uses now.
    pub(crate) fn container_status(&self, a: AccountArgs) -> OpResult {
        let u = self.must(&a.account)?;
        let name = name_of(&u.name);
        let Some((_, _, running)) = self.container_state(&name)? else {
            return Err(OpError::new(
                Code::NotFound,
                format!("no container for {}", u.name),
            ));
        };
        let mut out = json!({"container": name, "running": running});
        if running {
            let s = self.docker(&["stats", "--no-stream", "--format", "{{json .}}", &name])?;
            let v: Value =
                serde_json::from_str(s.trim()).map_err(|e| failed(format!("docker stats: {e}")))?;
            for k in ["CPUPerc", "MemUsage", "MemPerc", "PIDs", "BlockIO", "NetIO"] {
                out[k] = v.get(k).cloned().unwrap_or(Value::Null);
            }
        }
        Ok(out)
    }
}

/// A short, stable fingerprint (FNV-1a, 64 bits) of what a container was made with.
fn digest(parts: &[&str]) -> String {
    let mut h: u64 = 0xcbf2_9ce4_8422_2325;
    for p in parts {
        for b in p.bytes().chain([0]) {
            h ^= u64::from(b);
            h = h.wrapping_mul(0x0100_0000_01b3);
        }
    }
    format!("{h:016x}")
}

impl<S: Sys> Ops<S> {
    /// What the account sees of the machine: its own processors, memory and uptime, and
    /// nothing of the server's hardware. The cpuinfo is written in place (the container keeps
    /// the same file when a new CPU limit is applied without making it again).
    fn private_view(
        &self,
        state: &std::path::Path,
        limits: &Limits,
    ) -> Result<Vec<String>, OpError> {
        let c = &self.cfg.container;
        let mut v = Vec::new();
        if let Ok(host) = std::fs::read_to_string(&c.host_cpuinfo) {
            let n = limits.cpu.div_ceil(100).max(1) as usize;
            let path = state.join("cpuinfo");
            write_in_place(&path, clean_cpuinfo(&host, n).as_bytes())?;
            v.push(format!("--volume={}:/proc/cpuinfo:ro", path.display()));
            // nproc and OpenMP count the processors they may use from this, not the server's
            v.push(format!("--env=OMP_NUM_THREADS={n}"));
        }
        let lx = std::path::Path::new(&c.lxcfs);
        if !c.lxcfs.is_empty() && lx.join("proc/meminfo").exists() {
            for f in ["meminfo", "stat", "uptime", "loadavg", "diskstats", "swaps"] {
                let p = lx.join("proc").join(f);
                if p.exists() {
                    v.push(format!("--volume={}:/proc/{f}:ro", p.display()));
                }
            }
            let online = lx.join("sys/devices/system/cpu/online");
            if online.exists() {
                v.push(format!(
                    "--volume={}:/sys/devices/system/cpu/online:ro",
                    online.display()
                ));
            }
        }
        for d in &c.masked {
            if std::path::Path::new(d).is_dir() {
                v.push(format!(
                    "--mount=type=tmpfs,destination={d},tmpfs-size=4096,tmpfs-mode=0555,readonly"
                ));
            }
        }
        Ok(v)
    }
}

/// The server's /proc/cpuinfo for a container with `n` processors: the first `n` of them,
/// numbered as one package, without the hypervisor flag, and the model's name without the
/// virtual machine's words ("AMD EPYC-Genoa Processor" is "AMD EPYC Processor").
pub(crate) fn clean_cpuinfo(host: &str, n: usize) -> String {
    let mut out = String::new();
    let blocks = host.split("\n\n").filter(|b| b.contains("processor"));
    for (i, b) in blocks.take(n).enumerate() {
        for line in b.lines() {
            let (k, val) = match line.split_once(':') {
                Some((k, val)) => (k.trim_end(), val.trim()),
                None => continue,
            };
            let val = match k {
                "processor" | "core id" | "apicid" | "initial apicid" => i.to_string(),
                "physical id" => "0".into(),
                "siblings" | "cpu cores" => n.to_string(),
                "model name" => clean_model(val),
                "flags" => val
                    .split_whitespace()
                    .filter(|f| *f != "hypervisor")
                    .collect::<Vec<_>>()
                    .join(" "),
                _ => val.to_string(),
            };
            out.push_str(&format!("{k}\t: {val}\n"));
        }
        out.push('\n');
    }
    out
}

fn clean_model(m: &str) -> String {
    let words: Vec<String> = m
        .split_whitespace()
        .filter(|w| !w.starts_with('('))
        .filter(|w| {
            !["qemu", "kvm", "virtual", "common", "tcg"].contains(&w.to_ascii_lowercase().as_str())
        })
        .map(|w| {
            // a virtual CPU model's name: "EPYC-Genoa", "Skylake-Server-v2"
            match w.split_once('-') {
                Some((head, _)) if head.chars().all(|c| c.is_ascii_alphanumeric()) => head.into(),
                _ => w.into(),
            }
        })
        .collect();
    if words.is_empty() {
        "Processor".into()
    } else {
        words.join(" ")
    }
}

/// A file the container has mounted: rewritten in the same inode, so it sees the change.
fn write_in_place(path: &std::path::Path, data: &[u8]) -> Result<(), OpError> {
    use std::io::Write;
    use std::os::unix::fs::OpenOptionsExt;
    std::fs::OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(true)
        .mode(0o644)
        .open(path)
        .and_then(|mut f| f.write_all(data))
        .map_err(|e| failed(format!("{}: {e}", path.display())))
}

/// The agent's own file (root's, 0644), replaced at once.
fn write_file(path: &std::path::Path, data: &[u8]) -> Result<(), OpError> {
    use std::io::Write;
    use std::os::unix::fs::OpenOptionsExt;
    let tmp = path.with_extension("anvis-tmp");
    let _ = std::fs::remove_file(&tmp);
    let res = std::fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o644)
        .open(&tmp)
        .and_then(|mut f| {
            f.write_all(data)?;
            f.sync_all()
        })
        .and_then(|_| std::fs::rename(&tmp, path));
    res.map_err(|e| {
        let _ = std::fs::remove_file(&tmp);
        failed(format!("{}: {e}", path.display()))
    })
}
