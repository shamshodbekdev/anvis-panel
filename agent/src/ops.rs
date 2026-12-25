//! The closed set of operations. Each one validates its typed arguments, applies the
//! safety rules and converges the system to the requested state, so running it twice is
//! the same as running it once: the control plane can always retry.

use crate::proto::{Code, OpError, OpResult, args, failed, invalid, not_found, refused};
use crate::sys::{Sys, User};
use serde::Deserialize;
use serde_json::{Value, json};
use std::fs;
use std::os::unix::fs::{DirBuilderExt, PermissionsExt};
use std::path::{Path, PathBuf};

/// Where and how accounts live on this node.
#[derive(Debug, Clone)]
pub struct Config {
    pub node: String,
    /// Parent of the account directories: <home_base>/<account>/data is the home.
    pub home_base: PathBuf,
    /// Group every hosting account is a member of. An account's data directory is 0705
    /// <account>:<web_group>: group members get no access, so accounts cannot enter each
    /// other's data, while the web servers (never members) read it as "other".
    pub web_group: String,
    /// User the web server runs as (owner of the account's mod-tmp).
    pub web_user: String,
    pub default_shell: String,
    /// Accounts below this uid are never touched.
    pub min_uid: u32,
    /// Names that are never created, changed or removed.
    pub protected: Vec<String>,
    pub web: crate::web::WebConfig,
    pub mail: crate::mail::MailConfig,
    pub ftp: crate::ftp::FtpConfig,
    pub db: crate::db::DbConfig,
    pub pg: crate::pg::PgConfig,
    pub dns: crate::dns::DnsConfig,
    pub cron: crate::cron::CronConfig,
    pub container: crate::container::ContainerConfig,
    pub files: crate::files::FileConfig,
    pub lve: crate::lve::LveConfig,
}

impl Default for Config {
    fn default() -> Self {
        Config {
            node: "local".into(),
            home_base: "/var/www".into(),
            web_group: "anvisweb".into(),
            web_user: "apache".into(),
            default_shell: "/bin/bash".into(),
            min_uid: 1000,
            protected: [
                "root",
                "bin",
                "daemon",
                "adm",
                "lp",
                "sync",
                "shutdown",
                "halt",
                "mail",
                "operator",
                "games",
                "ftp",
                "nobody",
                "apache",
                "nginx",
                "mysql",
                "named",
                "postfix",
                "exim",
                "dovecot",
                "dovenull",
                "pdns",
                "systemd-network",
                "sshd",
                "chrony",
                "anvis",
                "www-root",
                "www-data",
                "polkitd",
                "tss",
                "dbus",
            ]
            .iter()
            .map(|s| s.to_string())
            .collect(),
            web: crate::web::WebConfig::default(),
            mail: crate::mail::MailConfig::default(),
            ftp: crate::ftp::FtpConfig::default(),
            db: crate::db::DbConfig::default(),
            pg: crate::pg::PgConfig::default(),
            dns: crate::dns::DnsConfig::default(),
            cron: crate::cron::CronConfig::default(),
            container: crate::container::ContainerConfig::default(),
            files: crate::files::FileConfig::default(),
            lve: crate::lve::LveConfig::default(),
        }
    }
}

pub struct Ops<S: Sys> {
    pub cfg: Config,
    pub sys: S,
    pub web_state: crate::web::apply::WebState,
}

/// Names an account may have: what useradd accepts, minus anything surprising.
pub fn valid_name(n: &str) -> bool {
    let b = n.as_bytes();
    !b.is_empty()
        && b.len() <= 32
        && b[0].is_ascii_lowercase()
        && b.iter()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || *c == b'_' || *c == b'-')
}

// A shell must be an absolute path to a plain program name, from a short allow-list.
const SHELLS: &[&str] = &[
    "/bin/bash",
    "/bin/sh",
    "/usr/bin/bash",
    "/sbin/nologin",
    "/usr/sbin/nologin",
    "/bin/false",
];

/// A real sha512-crypt hash of nothing anyone knows: checking a password against it costs
/// the same as a real check, so an unknown account answers as slowly as a wrong password.
fn dummy_hash() -> &'static str {
    static H: std::sync::OnceLock<String> = std::sync::OnceLock::new();
    H.get_or_init(|| pwhash::sha512_crypt::hash("anvis-dummy-password").unwrap_or_default())
}

impl<S: Sys> Ops<S> {
    pub fn dispatch(&self, op: &str, a: Value) -> OpResult {
        match op {
            "ping" => Ok(json!({"node": self.cfg.node, "version": crate::VERSION})),
            "account.ensure" => self.account_ensure(args(a)?),
            "account.set_password" => self.set_password(args(a)?),
            "account.verify_password" => self.verify_password(args(a)?),
            "account.lock" => self.lock(args(a)?, true),
            "account.unlock" => self.lock(args(a)?, false),
            "account.delete" => self.delete(args(a)?),
            "quota.set" => self.quota_set(args(a)?),
            "quota.get" => self.quota_get(args(a)?),
            "lve.apply" => self.lve_apply(args(a)?),
            "web.apply" => self.web_apply(args(a)?),
            "web.remove" => self.web_remove(args(a)?),
            "cert.selfsigned" => self.cert_selfsigned(args(a)?),
            "cert.install" => self.cert_install(args(a)?),
            "cert.delete" => self.cert_delete(args(a)?),
            "web.traffic" => self.web_traffic(),
            "panel.cert.info" => self.panel_cert_info(args(a)?),
            "panel.cert.install" => self.panel_cert_install(args(a)?),
            "mail.domain.set" => self.mail_domain_set(args(a)?),
            "mail.domain.remove" => self.mail_domain_remove(args(a)?),
            "db.create" => self.db_create(args(a)?),
            "db.drop" => self.db_drop(args(a)?),
            "db.user.set" => self.db_user_set(args(a)?),
            "db.user.drop" => self.db_user_drop(args(a)?),
            "db.suspend" => self.db_suspend(args(a)?),
            "db.limits" => self.db_limits(args(a)?),
            "db.watchdog" => self.db_watchdog(args(a)?),
            "db.release" => self.db_release(args(a)?),
            "db.sizes" => self.db_sizes(args(a)?),
            "db.version" => self.db_version(),
            "db.session.open" => self.db_session_open(args(a)?),
            "pg.db.create" => self.pg_db_create(args(a)?),
            "pg.db.drop" => self.pg_db_drop(args(a)?),
            "pg.user.set" => self.pg_user_set(args(a)?),
            "pg.user.drop" => self.pg_user_drop(args(a)?),
            "pg.suspend" => self.pg_suspend(args(a)?),
            "pg.sizes" => self.pg_sizes(args(a)?),
            "db.session.sweep" => self.db_session_sweep(args(a)?),
            "dns.zone.get" => self.dns_zone_get(args(a)?),
            "dns.zone.create" => self.dns_zone_create(args(a)?),
            "dns.zone.remove" => self.dns_zone_remove(args(a)?),
            "dns.record.set" => self.dns_record_set(args(a)?),
            "dns.record.delete" => self.dns_record_delete(args(a)?),
            op if op.starts_with("file.") => self.file_op(&op[5..], a),
            "cron.set" => self.cron_set(args(a)?),
            "cron.remove" => self.cron_remove(args(a)?),
            "ftp.user.set" => self.ftp_user_set(args(a)?),
            "ftp.user.remove" => self.ftp_user_remove(args(a)?),
            "mail.dkim" => self.mail_dkim(args(a)?),
            "mail.box.set" => self.mail_box_set(args(a)?),
            "mail.box.remove" => self.mail_box_remove(args(a)?),
            "guard.usage" => self.guard_usage(args(a)?),
            "container.ensure" => self.container_ensure(args(a)?),
            "container.remove" => self.container_remove(args(a)?),
            "container.status" => self.container_status(args(a)?),
            "ssh.access" => self.ssh_access(args(a)?),
            "container.apps" => self.container_apps(args(a)?),
            "container.app.restart" => self.container_app_restart(args(a)?),
            "container.app.log" => self.container_app_log(args(a)?),
            "container.apps.status" => self.container_apps_status(args(a)?),
            _ => Err(OpError::new(
                Code::Unsupported,
                format!("unknown operation {op}"),
            )),
        }
    }

    pub(crate) fn home_of(&self, name: &str) -> PathBuf {
        self.cfg.home_base.join(name).join("data")
    }

    pub(crate) fn check_account_name(&self, name: &str) -> Result<(), OpError> {
        if !valid_name(name) {
            return Err(invalid(format!("invalid account name {name:?}")));
        }
        if self.cfg.protected.iter().any(|p| p == name) {
            return Err(refused(format!("{name} is a system account")));
        }
        Ok(())
    }

    /// The account, if it exists and is one AnvisPanel manages (a regular uid, home in
    /// the account tree). Anything else with that name is refused, never adopted.
    pub(crate) fn managed(&self, name: &str) -> Result<Option<User>, OpError> {
        self.check_account_name(name)?;
        let Some(u) = self.sys.user(name) else {
            return Ok(None);
        };
        if u.uid < self.cfg.min_uid {
            return Err(refused(format!(
                "{name} is a system account (uid below {})",
                self.cfg.min_uid
            )));
        }
        if Path::new(&u.home) != self.home_of(name) {
            return Err(OpError::new(
                Code::Exists,
                format!("{name} exists and is not a hosting account"),
            ));
        }
        Ok(Some(u))
    }

    pub(crate) fn must(&self, name: &str) -> Result<User, OpError> {
        self.managed(name)?
            .ok_or_else(|| not_found(format!("no such account: {name}")))
    }

    fn account_ensure(&self, a: EnsureArgs) -> OpResult {
        let shell = a.shell.unwrap_or_else(|| self.cfg.default_shell.clone());
        if !SHELLS.contains(&shell.as_str()) {
            return Err(invalid(format!("shell {shell} is not allowed")));
        }
        let home = self.home_of(&a.name);
        let user = match self.managed(&a.name)? {
            Some(u) => {
                if u.shell != shell {
                    self.sys
                        .run(&["/usr/sbin/usermod", "-s", &shell, &a.name], None)?;
                }
                u
            }
            None => {
                let home_s = home.to_string_lossy();
                let mut argv = vec!["/usr/sbin/useradd", "-M", "-d", &home_s, "-s", &shell];
                // the account's own group: created with it unless it is left from before
                if self.sys.group_exists(&a.name) {
                    argv.extend(["-g", a.name.as_str()]);
                } else {
                    argv.push("-U");
                }
                if self.sys.group_exists(&self.cfg.web_group) {
                    argv.extend(["-G", self.cfg.web_group.as_str()]);
                }
                argv.push(&a.name);
                self.sys.run(&argv, None)?;
                self.sys
                    .user(&a.name)
                    .ok_or_else(|| failed("useradd reported success but the account is missing"))?
            }
        };
        self.layout(&user)?;
        if let Some(pw) = a.password {
            self.write_hash(&a.name, &hash(&pw)?, false)?;
        }
        Ok(json!({"name": user.name, "uid": user.uid, "gid": user.gid, "home": home}))
    }

    /// The account's directory tree. The two top levels are converged (they are owned by
    /// root and the account cannot replace them); directories inside the home belong to
    /// the account, so missing ones are created and existing ones are left alone.
    fn layout(&self, u: &User) -> Result<(), OpError> {
        let top = self.cfg.home_base.join(&u.name);
        let data = top.join("data");
        let web_gid = self.sys.gid_of(&self.cfg.web_group).unwrap_or(u.gid);
        let web_uid = self.sys.uid_of(&self.cfg.web_user).unwrap_or(0);
        self.dir(&top, 0o751, 0, u.gid, true)?;
        self.dir(&data, 0o705, u.uid, web_gid, true)?;
        for (sub, mode, uid) in [
            ("www", 0o755, u.uid),
            ("logs", 0o770, u.uid),
            ("php-bin", 0o751, u.uid),
            ("bin-tmp", 0o700, u.uid),
            ("mod-tmp", 0o2770, web_uid),
        ] {
            self.dir(&data.join(sub), mode, uid, u.gid, false)?;
        }
        Ok(())
    }

    fn dir(&self, p: &Path, mode: u32, uid: u32, gid: u32, converge: bool) -> Result<(), OpError> {
        match fs::symlink_metadata(p) {
            Ok(m) if m.file_type().is_symlink() || !m.is_dir() => {
                return Err(refused(format!(
                    "{} exists and is not a directory",
                    p.display()
                )));
            }
            Ok(_) if !converge => return Ok(()),
            Ok(_) => {}
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
                fs::DirBuilder::new()
                    .mode(0o700)
                    .create(p)
                    .map_err(|e| failed(format!("mkdir {}: {e}", p.display())))?;
            }
            Err(e) => return Err(failed(format!("{}: {e}", p.display()))),
        }
        self.sys.lchown(p, uid, gid)?;
        fs::set_permissions(p, fs::Permissions::from_mode(mode))
            .map_err(|e| failed(format!("chmod {}: {e}", p.display())))
    }

    /// Writes a password hash, keeping the account locked if it was.
    fn write_hash(&self, name: &str, hash: &str, lock: bool) -> Result<(), OpError> {
        let locked = lock || self.sys.shadow_hash(name).is_some_and(|h| is_locked(&h));
        let line = format!("{name}:{}{hash}\n", if locked { "!" } else { "" });
        self.sys
            .run(&["/usr/sbin/chpasswd", "-e"], Some(line.as_bytes()))
            .map(|_| ())
    }

    fn set_password(&self, a: PasswordArgs) -> OpResult {
        self.must(&a.name)?;
        self.write_hash(&a.name, &hash(&a.password)?, false)?;
        Ok(json!({}))
    }

    fn verify_password(&self, a: PasswordArgs) -> OpResult {
        // never an error for a missing account: the answer is just "no", after the same work
        let stored = match self.managed(&a.name) {
            Ok(Some(_)) => self.sys.shadow_hash(&a.name).unwrap_or_default(),
            _ => String::new(),
        };
        let usable = stored.starts_with('$') && !a.password.is_empty();
        let ok = pwhash::unix::verify(&a.password, if usable { &stored } else { dummy_hash() })
            && usable;
        // md5-crypt hashes from the previous panel: the control plane may re-hash on success
        Ok(json!({"ok": ok, "legacy": ok && stored.starts_with("$1$")}))
    }

    fn lock(&self, a: LockArgs, lock: bool) -> OpResult {
        self.must(&a.name)?;
        let h = self.sys.shadow_hash(&a.name).unwrap_or_default();
        let bare = h.trim_start_matches('!');
        // "!!" or "" (no password yet) cannot sign in either way: nothing to change
        if bare.starts_with('$') && lock != is_locked(&h) {
            let line = format!("{}:{}{}\n", a.name, if lock { "!" } else { "" }, bare);
            self.sys
                .run(&["/usr/sbin/chpasswd", "-e"], Some(line.as_bytes()))?;
        }
        if lock && a.kill_processes {
            // exit status 1 = there was nothing to stop
            match self
                .sys
                .run(&["/usr/bin/pkill", "-KILL", "-u", &a.name], None)
            {
                Ok(_) => {}
                Err(e) if e.message.contains("exit status: 1") => {}
                Err(e) => return Err(e),
            }
        }
        Ok(json!({"locked": lock}))
    }

    fn delete(&self, a: DeleteArgs) -> OpResult {
        let Some(u) = self.managed(&a.name)? else {
            return Ok(json!({"deleted": false})); // already gone: success, like the panel
        };
        // a site configuration naming a removed user would stop nginx and Apache from
        // loading: the sites go first
        let web = &self.cfg.web;
        let vhost_dirs =
            [&web.nginx_vhosts, &web.apache_vhosts].map(|d| Path::new(d).join(&u.name));
        for dir in &vhost_dirs {
            if let Ok(list) = fs::read_dir(dir)
                && list
                    .flatten()
                    .any(|e| e.file_name().to_string_lossy().ends_with(".conf"))
            {
                return Err(refused(format!("{} still has sites", u.name)));
            }
        }
        // a uid is reused by the next account, so its limits go first
        if let Some(mount) = &a.quota_mount {
            check_mount(mount)?;
            self.sys.run(
                &[
                    "/usr/sbin/setquota",
                    "-u",
                    &a.name,
                    "0",
                    "0",
                    "0",
                    "0",
                    mount,
                ],
                None,
            )?;
        }
        let _ = self
            .sys
            .run(&["/usr/bin/pkill", "-KILL", "-u", &a.name], None);
        self.sys.run(&["/usr/sbin/userdel", &a.name], None)?;
        // CageFS's userdel hook leaves (or makes again) the account's lock file
        self.cagefs_leftovers(&a.name);
        let top = self.cfg.home_base.join(&u.name);
        match fs::symlink_metadata(&top) {
            // remove_dir_all does not follow symlinks inside the tree
            Ok(m) if m.is_dir() && !m.file_type().is_symlink() => fs::remove_dir_all(&top)
                .map_err(|e| failed(format!("remove {}: {e}", top.display())))?,
            Ok(_) => return Err(refused(format!("{} is not a directory", top.display()))),
            Err(_) => {}
        }
        // certificates (private keys) and the emptied configuration directories
        for dir in vhost_dirs
            .iter()
            .chain([&Path::new(&web.cert_dir).join(&u.name)])
        {
            match fs::symlink_metadata(dir) {
                Ok(m) if m.is_dir() => fs::remove_dir_all(dir)
                    .map_err(|e| failed(format!("remove {}: {e}", dir.display())))?,
                Ok(_) => remove_opt_file(dir)?,
                Err(_) => {}
            }
        }
        let spool = PathBuf::from("/var/spool/mail").join(&u.name);
        if fs::symlink_metadata(&spool).is_ok_and(|m| m.is_file()) {
            let _ = fs::remove_file(spool);
        }
        Ok(json!({"deleted": true}))
    }

    fn quota_set(&self, a: QuotaArgs) -> OpResult {
        self.must(&a.name)?;
        check_mount(&a.mount)?;
        let soft_kb = a.block_soft_kb.unwrap_or(a.block_hard_kb);
        let soft_inodes = a.inode_soft.unwrap_or(a.inode_hard);
        if soft_kb > a.block_hard_kb && a.block_hard_kb > 0
            || soft_inodes > a.inode_hard && a.inode_hard > 0
        {
            return Err(invalid("a soft limit is above its hard limit"));
        }
        let v = [soft_kb, a.block_hard_kb, soft_inodes, a.inode_hard].map(|n| n.to_string());
        self.sys.run(
            &[
                "/usr/sbin/setquota",
                "-u",
                &a.name,
                &v[0],
                &v[1],
                &v[2],
                &v[3],
                &a.mount,
            ],
            None,
        )?;
        Ok(json!({}))
    }

    fn quota_get(&self, a: QuotaGetArgs) -> OpResult {
        let u = self.must(&a.name)?;
        check_mount(&a.mount)?;
        let out = self.sys.run(
            &["/usr/sbin/repquota", "-u", "-n", "-O", "csv", &a.mount],
            None,
        )?;
        parse_repquota(&out, u.uid)
            .ok_or_else(|| not_found(format!("no quota record for {}", a.name)))
    }
}

/// A real hash behind "!" (usermod -L). A bare "!!" from useradd means "no password yet".
fn is_locked(h: &str) -> bool {
    h.starts_with('!') && h.trim_start_matches('!').starts_with('$')
}

fn check_mount(m: &str) -> Result<(), OpError> {
    if !m.starts_with('/') || m.contains("..") || m.contains('\0') || m.len() > 255 {
        return Err(invalid(format!("invalid mount point {m:?}")));
    }
    Ok(())
}

/// sha512-crypt, as the distributions do (`ENCRYPT_METHOD SHA512`).
pub fn hash(password: &str) -> Result<String, OpError> {
    if password.is_empty() || password.len() > 1024 || password.contains(['\n', '\0']) {
        return Err(invalid("unacceptable password"));
    }
    pwhash::sha512_crypt::hash(password).map_err(|e| failed(format!("hash: {e}")))
}

/// `repquota -O csv` → the record of a uid (blocks in KiB).
pub fn parse_repquota(csv: &str, uid: u32) -> Option<Value> {
    let want = format!("#{uid}");
    let line = csv
        .lines()
        .find(|l| l.split(',').next() == Some(want.as_str()))?;
    let f: Vec<&str> = line.split(',').collect();
    let n = |i: usize| f.get(i).and_then(|s| s.parse::<u64>().ok()).unwrap_or(0);
    Some(json!({
        "block_used_kb": n(3), "block_soft_kb": n(4), "block_hard_kb": n(5),
        "inode_used": n(7), "inode_soft": n(8), "inode_hard": n(9),
    }))
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct EnsureArgs {
    name: String,
    #[serde(default)]
    shell: Option<String>,
    #[serde(default)]
    password: Option<String>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct PasswordArgs {
    name: String,
    password: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct LockArgs {
    name: String,
    #[serde(default)]
    kill_processes: bool,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct DeleteArgs {
    name: String,
    #[serde(default)]
    quota_mount: Option<String>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct QuotaArgs {
    name: String,
    mount: String,
    block_hard_kb: u64,
    #[serde(default)]
    block_soft_kb: Option<u64>,
    #[serde(default)]
    inode_hard: u64,
    #[serde(default)]
    inode_soft: Option<u64>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct QuotaGetArgs {
    name: String,
    mount: String,
}

fn remove_opt_file(p: &Path) -> Result<(), OpError> {
    match fs::remove_file(p) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => {
            Err(failed(format!("remove {}: {e}", p.display())))
        }
        _ => Ok(()),
    }
}
