//! An account's container (docs/HOSTING-CONTAINERS.md): everything the account runs — PHP-FPM,
//! its apps and bots, cron, its SSH sessions — in one container of the `anvis-runtime` image,
//! as the account's UID, without capabilities, with a read-only root and the plan's limits.
//! Only the account's home is mounted (at the same path), plus the database sockets.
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
    /// The block device whose IO is limited (the disk holding the homes), e.g. /dev/vda.
    /// Empty: no IO limit.
    pub io_device: String,
    /// The database servers' socket directories, mounted read-only.
    pub sockets: Vec<String>,
    /// Size of the private /tmp, MB (counts in the memory limit).
    pub tmp_mb: u32,
}

impl Default for ContainerConfig {
    fn default() -> Self {
        ContainerConfig {
            docker: "/usr/bin/docker".into(),
            image: "anvis-runtime:latest".into(),
            network: "anvis-hosting".into(),
            io_device: String::new(),
            sockets: vec!["/var/lib/mysql".into(), "/run/postgresql".into()],
            tmp_mb: 256,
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
    fn container_state(&self, name: &str) -> Result<Option<(String, String, bool)>, OpError> {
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

        let state = self.container_state(&name)?;
        let action = match &state {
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
            let running = state.map(|s| s.2).unwrap_or(false);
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
