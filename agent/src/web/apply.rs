//! web.apply / web.remove: put a site's configuration in place, have the servers check
//! the whole configuration, roll back if they refuse it, and reload — with concurrent
//! changes sharing one reload.

use super::{Site, WebConfig, apache, nginx};
use crate::ops::{Ops, valid_name};
use crate::proto::{OpError, OpResult, failed, invalid, not_found, refused};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;
use std::fs;
use std::io::Write;
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::sync::{Condvar, Mutex};
use std::time::Duration;

/// Shared state of the web operations of one agent.
#[derive(Default)]
pub struct WebState {
    /// Held from writing files until the servers accepted them, so one change is never
    /// judged (or rolled back) by another change's files.
    edit: Mutex<()>,
    reload: Mutex<Reload>,
    reloaded: Condvar,
}

#[derive(Default)]
struct Reload {
    requested: u64,
    done: u64,
    running: bool,
    last_error: Option<String>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ApplyArgs {
    pub site: Site,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct RemoveArgs {
    pub account: String,
    pub name: String,
}

/// A file's content before a change, to put back if the change is refused.
struct Saved {
    path: PathBuf,
    before: Option<Vec<u8>>,
}

fn read_opt(p: &Path) -> Result<Option<Vec<u8>>, OpError> {
    match fs::read(p) {
        Ok(b) => Ok(Some(b)),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(None),
        Err(e) => Err(failed(format!("read {}: {e}", p.display()))),
    }
}

/// Writes through a temporary file in the same directory and renames it into place, so
/// a server never reads half a file. The temporary name does not match "*.conf".
fn write_atomic(p: &Path, data: &[u8]) -> Result<(), OpError> {
    let dir = p.parent().ok_or_else(|| failed("no parent directory"))?;
    fs::DirBuilder::new()
        .recursive(true)
        .mode(0o755)
        .create(dir)
        .map_err(|e| failed(format!("mkdir {}: {e}", dir.display())))?;
    let tmp = dir.join(format!(
        ".{}.anvis-tmp",
        p.file_name().unwrap_or_default().to_string_lossy()
    ));
    let _ = fs::remove_file(&tmp);
    let mut f = fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o644)
        .open(&tmp)
        .map_err(|e| failed(format!("write {}: {e}", tmp.display())))?;
    f.write_all(data)
        .and_then(|_| f.sync_all())
        .map_err(|e| failed(format!("write {}: {e}", tmp.display())))?;
    fs::rename(&tmp, p).map_err(|e| failed(format!("rename {}: {e}", p.display())))
}

fn remove_opt(p: &Path) -> Result<(), OpError> {
    match fs::remove_file(p) {
        Ok(()) => Ok(()),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(()),
        Err(e) => Err(failed(format!("remove {}: {e}", p.display()))),
    }
}

fn restore(saved: &[Saved]) {
    for s in saved.iter().rev() {
        let _ = match &s.before {
            Some(b) => write_atomic(&s.path, b),
            None => remove_opt(&s.path),
        };
    }
}

/// A site's logrotate file: rotated by root where the logs are (the node's directory, root's),
/// copied and emptied in place so nginx and Apache keep writing to the same file. Not as the
/// account into its data/logs: upstream logrotate cannot give the copy the web server's owner
/// as the account, and nginx hands the files to its worker user on every reopen.
pub(crate) fn logrotate(cfg: &WebConfig, site: &str) -> String {
    format!(
        "# AnvisPanel: the logs of {site}, kept 10 days\n\
         {log}/{site}.access.log {log}/{site}.error.log {{\n\
         \tdaily\n\trotate 10\n\tcompress\n\tdelaycompress\n\tcopytruncate\n\tmissingok\n\tnotifempty\n\
         }}\n",
        log = cfg.log_dir,
    )
}

/// The first lines of a server's complaint: enough to see what is wrong.
fn short(e: OpError) -> OpError {
    let mut m = e.message;
    if m.len() > 1500 {
        let mut cut = 1500;
        while !m.is_char_boundary(cut) {
            cut -= 1;
        }
        m.truncate(cut);
        m.push('…');
    }
    OpError { message: m, ..e }
}

impl<S: Sys> Ops<S> {
    fn wcfg(&self) -> &WebConfig {
        &self.cfg.web
    }

    pub fn web_apply(&self, a: ApplyArgs) -> OpResult {
        let mut site = a.site;
        site.validate()?;
        self.check_owner(&site.account)?;
        if self.cfg.web.apache.is_none() && apache::needed(&site) {
            return Err(refused("this node has no Apache for PHP sites"));
        }
        self.resolve_certificate(&mut site)?;
        self.ensure_docroot(&site)?;
        self.ensure_logs(&site)?;

        let cfg = self.wcfg();
        let mut files: Vec<(PathBuf, Option<String>)> = vec![(
            nginx::path(cfg, &site).into(),
            Some(nginx::render(cfg, &site)),
        )];
        if self.cfg.web.apache.is_some() {
            files.push((apache::path(cfg, &site).into(), apache::render(cfg, &site)));
        }
        if site.rate_limit.is_some() {
            files.push((
                format!("{}/conf.d/anvis-limits.conf", cfg.nginx_etc).into(),
                Some(nginx::limit_zones()),
            ));
        }
        // the previous panel's own per-site rate limit refers to zones it defined
        files.push((
            format!(
                "{}/vhosts-resources/{}/dynamic/reqlimit.conf",
                cfg.nginx_etc, site.name
            )
            .into(),
            None,
        ));
        let changed = self.replace_checked(files)?;
        if changed {
            self.reload()?;
        }
        self.write_logrotate(&site)?;
        Ok(json!({"changed": changed}))
    }

    /// The site's logs rotate daily (see logrotate()).
    fn write_logrotate(&self, site: &Site) -> Result<(), OpError> {
        let Some(dir) = &self.cfg.web.logrotate_dir else {
            return Ok(());
        };
        let path = Path::new(dir).join(&site.name);
        let text = logrotate(&self.cfg.web, &site.name);
        if read_opt(&path)?.as_deref() != Some(text.as_bytes()) {
            write_atomic(&path, text.as_bytes())?;
        }
        Ok(())
    }

    pub fn web_remove(&self, a: RemoveArgs) -> OpResult {
        if !valid_name(&a.account) || !super::valid_domain(&a.name, false) {
            return Err(invalid("invalid account or site name"));
        }
        let cfg = self.wcfg();
        let mut files: Vec<(PathBuf, Option<String>)> = vec![(
            format!("{}/{}/{}.conf", cfg.nginx_vhosts, a.account, a.name).into(),
            None,
        )];
        if self.cfg.web.apache.is_some() {
            files.push((
                format!("{}/{}/{}.conf", cfg.apache_vhosts, a.account, a.name).into(),
                None,
            ));
        }
        let changed = self.replace_checked(files)?;
        if changed {
            self.reload()?;
        }
        if let Some(dir) = &cfg.logrotate_dir {
            remove_opt(&Path::new(dir).join(&a.name))?;
        }
        // the node's copy of the logs goes with the site (as in the panel); the link in
        // the account's data/logs is the customer's, like the site files
        for kind in ["access", "error"] {
            let path = Path::new(&cfg.log_dir).join(format!("{}.{kind}.log", a.name));
            if fs::symlink_metadata(&path).is_ok_and(|m| m.is_file()) {
                remove_opt(&path)?;
            }
        }
        Ok(json!({"changed": changed}))
    }

    /// Puts every file in its new state (None = absent), has nginx and Apache check the
    /// whole configuration and restores everything if either refuses. Returns whether
    /// anything changed.
    fn replace_checked(&self, files: Vec<(PathBuf, Option<String>)>) -> Result<bool, OpError> {
        let _edit = self
            .web_state
            .edit
            .lock()
            .unwrap_or_else(|p| p.into_inner());
        let mut saved = Vec::new();
        for (path, new) in &files {
            let before = read_opt(path)?;
            if before.as_deref() == new.as_ref().map(|s| s.as_bytes()) {
                continue;
            }
            let res = match new {
                Some(text) => write_atomic(path, text.as_bytes()),
                None => remove_opt(path),
            };
            saved.push(Saved {
                path: path.clone(),
                before,
            });
            if let Err(e) = res {
                restore(&saved);
                return Err(e);
            }
        }
        if saved.is_empty() {
            return Ok(false);
        }
        if let Err(e) = self.test_config() {
            restore(&saved);
            return Err(short(e));
        }
        Ok(true)
    }

    fn test_config(&self) -> Result<(), OpError> {
        let w = &self.cfg.web;
        self.sys.run(&[&w.nginx, "-t", "-q"], None)?;
        if let Some(apache) = &w.apache {
            self.sys.run(&[apache, "-t"], None)?;
        }
        Ok(())
    }

    /// Reloads both servers. Calls that arrive while a reload is being prepared share it:
    /// a burst of a hundred site changes costs one or two reloads, not a hundred.
    pub(crate) fn reload(&self) -> Result<(), OpError> {
        let st = &self.web_state;
        let mut r = st.reload.lock().unwrap_or_else(|p| p.into_inner());
        r.requested += 1;
        let mine = r.requested;
        loop {
            if r.done >= mine {
                return match &r.last_error {
                    Some(e) => Err(failed(e.clone())),
                    None => Ok(()),
                };
            }
            if r.running {
                r = st.reloaded.wait(r).unwrap_or_else(|p| p.into_inner());
                continue;
            }
            r.running = true;
            drop(r);
            std::thread::sleep(Duration::from_millis(self.cfg.web.reload_delay_ms));
            let target = st
                .reload
                .lock()
                .unwrap_or_else(|p| p.into_inner())
                .requested;
            let w = &self.cfg.web;
            let mut res = self.signal(&[&w.nginx, "-s", "reload"], &w.nginx_pid);
            if let (Ok(()), Some(apache)) = (&res, &w.apache) {
                res = self.signal(&[apache, "-k", "graceful"], &w.apache_pid);
            }
            r = st.reload.lock().unwrap_or_else(|p| p.into_inner());
            r.running = false;
            r.done = target;
            r.last_error = res.err().map(|e| short(e).message);
            st.reloaded.notify_all();
        }
    }

    /// Asks a server to reload and waits until only the new configuration answers: both
    /// servers re-read it before starting a new generation of workers, and the old
    /// workers stop accepting connections (nginx marks them "shutting down"; Apache's
    /// exit). A server that is not running is only signalled. Old workers busy with a long
    /// request do not hold the change up beyond reload_wait_ms once new ones run.
    fn signal(&self, argv: &[&str], pidfile: &str) -> Result<(), OpError> {
        let Some(before) = self.sys.children(pidfile) else {
            self.sys.run(argv, None)?;
            return Ok(());
        };
        let old: Vec<u32> = before.iter().map(|(p, _)| *p).collect();
        self.sys.run(argv, None)?;
        let deadline =
            std::time::Instant::now() + Duration::from_millis(self.cfg.web.reload_wait_ms);
        let mut started = false;
        loop {
            match self.sys.children(pidfile) {
                None => return Err(failed(format!("{} stopped while reloading", argv[0]))),
                Some(now) => {
                    started = started || now.iter().any(|(p, _)| !old.contains(p));
                    let old_done = now
                        .iter()
                        .filter(|(p, _)| old.contains(p))
                        .all(|(_, cmd)| cmd.contains("shutting down"));
                    if started && old_done {
                        return Ok(());
                    }
                }
            }
            if std::time::Instant::now() >= deadline {
                return if started {
                    Ok(())
                } else {
                    Err(failed(format!(
                        "{} did not start new workers after reloading",
                        argv[0]
                    )))
                };
            }
            std::thread::sleep(Duration::from_millis(10));
        }
    }

    /// The site belongs to an existing ordinary account.
    pub(crate) fn check_owner(&self, account: &str) -> Result<(), OpError> {
        match self.sys.user(account) {
            None => Err(not_found(format!("no account {account}"))),
            Some(u)
                if u.uid < self.cfg.min_uid || self.cfg.protected.iter().any(|p| p == account) =>
            {
                Err(refused(format!("{account} is not a hosting account")))
            }
            Some(_) => Ok(()),
        }
    }

    /// Uses the certificate file that exists: with the chain appended (.crtca) if there is
    /// one, the certificate alone (.crt) otherwise; the key must exist too.
    fn resolve_certificate(&self, site: &mut Site) -> Result<(), OpError> {
        let Some(t) = &mut site.tls else {
            return Ok(());
        };
        let base = Path::new(&self.cfg.web.cert_dir).join(&site.account);
        let exists = |ext: &str| {
            fs::symlink_metadata(base.join(format!("{}.{ext}", t.cert)))
                .map(|m| m.is_file())
                .unwrap_or(false)
        };
        if !exists("key") {
            return Err(not_found(format!("certificate {} has no key file", t.cert)));
        }
        t.chain = if exists("crtca") {
            true
        } else if exists("crt") {
            false
        } else {
            return Err(not_found(format!(
                "certificate {} has no certificate file",
                t.cert
            )));
        };
        Ok(())
    }

    /// Creates the site's log files (log_dir 0711 root; files 0660 web user:account group)
    /// and links them into the account's data/logs, as the account itself, so the
    /// customer reads their logs without reaching the node's log directory.
    fn ensure_logs(&self, site: &Site) -> Result<(), OpError> {
        let dir = Path::new(&self.cfg.web.log_dir);
        if !dir.is_dir() {
            fs::DirBuilder::new()
                .recursive(true)
                .mode(0o711)
                .create(dir)
                .map_err(|e| failed(format!("mkdir {}: {e}", dir.display())))?;
        }
        let user = self
            .sys
            .user(&site.account)
            .ok_or_else(|| not_found(format!("no account {}", site.account)))?;
        let web_uid = self.sys.uid_of(&self.cfg.web_user).unwrap_or(0);
        let logs = self.cfg.home_base.join(&site.account).join("data/logs");
        for kind in ["access", "error"] {
            let name = format!("{}.{kind}.log", site.name);
            let path = dir.join(&name);
            if fs::symlink_metadata(&path).is_err() {
                let f = fs::OpenOptions::new()
                    .write(true)
                    .create_new(true)
                    .mode(0o660)
                    .open(&path)
                    .map_err(|e| failed(format!("create {}: {e}", path.display())))?;
                // exactly 0660, whatever the umask
                f.set_permissions(fs::Permissions::from_mode(0o660))
                    .map_err(|e| failed(format!("chmod {}: {e}", path.display())))?;
                self.sys.lchown(&path, web_uid, user.gid)?;
            }
            if logs.is_dir() && fs::symlink_metadata(logs.join(&name)).is_err() {
                let (from, to) = (
                    path.display().to_string(),
                    logs.join(&name).display().to_string(),
                );
                // a link the account cannot make is not worth failing the site for
                let _ = self.sys.run(
                    &[
                        &self.cfg.web.runuser,
                        "-u",
                        &site.account,
                        "--",
                        "/usr/bin/ln",
                        "--",
                        &from,
                        &to,
                    ],
                    None,
                );
            }
        }
        Ok(())
    }

    /// Creates the document root as the account itself (never as root inside a directory
    /// the account controls, where a planted symlink could redirect the write).
    fn ensure_docroot(&self, site: &Site) -> Result<(), OpError> {
        let data = self.cfg.home_base.join(&site.account).join("data");
        if !data.is_dir() {
            return Err(not_found(format!("{} has no data directory", site.account)));
        }
        let dir = data.join(&site.docroot);
        if fs::symlink_metadata(&dir)
            .map(|m| m.is_dir())
            .unwrap_or(false)
        {
            return Ok(());
        }
        let d = dir.display().to_string();
        self.sys.run(
            &[
                &self.cfg.web.runuser,
                "-u",
                &site.account,
                "--",
                "/usr/bin/mkdir",
                "-p",
                "--",
                &d,
            ],
            None,
        )?;
        // a new site answers with a page of its own until the account uploads one (only in
        // the directory just made, written as the account)
        let index = dir.join("index.html").display().to_string();
        self.sys.run(
            &[
                &self.cfg.web.runuser,
                "-u",
                &site.account,
                "--",
                "/usr/bin/tee",
                "--",
                &index,
            ],
            Some(placeholder(&site.name).as_bytes()),
        )?;
        Ok(())
    }
}

/// The first page of a new site. The name is a checked host name (letters, digits, dots,
/// hyphens), so it goes into the page as it is.
fn placeholder(name: &str) -> String {
    format!(
        "<!DOCTYPE html>\n<html lang=\"uz\">\n<head>\n<meta charset=\"utf-8\">\n\
         <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n\
         <title>{name}</title>\n<style>body{{margin:0;min-height:100vh;display:grid;place-items:center;\
         font:16px/1.5 system-ui,sans-serif;color:#1f2937;background:#f8fafc}}main{{text-align:center;padding:2rem}}\
         h1{{font-size:1.6rem;margin:0 0 .5rem}}p{{margin:0;color:#64748b}}</style>\n</head>\n<body>\n<main>\n\
         <h1>{name}</h1>\n<p>Sayt tayyor. Fayllaringizni <code>index.html</code> o'rniga yuklang.</p>\n\
         </main>\n</body>\n</html>\n"
    )
}
