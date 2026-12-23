//! Mail domains and mailboxes: the lines exim and Dovecot read, in the layout the
//! previous panel wrote (docs/ISPMGR-COMPAT.md, "Mail, FTP and databases"), and the
//! mailbox directories. Directories inside an account's home are made and removed as the
//! account itself, so a symlink it planted cannot point the agent anywhere else.

use crate::maps::{self, NewFile, clean, edit, remove, upsert};
use crate::ops::Ops;
use crate::proto::{OpError, OpResult, failed, invalid, not_found, refused};
use crate::sys::Sys;
use crate::web::{valid_domain, valid_email};
use serde::Deserialize;
use serde_json::json;
use std::path::{Path, PathBuf};

/// Where the mail servers' files live.
#[derive(Clone, Debug)]
pub struct MailConfig {
    pub exim_dir: String,
    pub dovecot_passwd: String,
    /// Owner of exim's map files and keys, and the group that reads dovecot.passwd.
    pub exim_user: String,
    pub dovecot_group: String,
    /// The host's sendmail, given the containers' mail (mailgate).
    pub sendmail: String,
}

impl Default for MailConfig {
    fn default() -> Self {
        MailConfig {
            exim_dir: "/etc/exim".into(),
            dovecot_passwd: "/etc/dovecot/dovecot.passwd".into(),
            exim_user: "exim".into(),
            dovecot_group: "dovecot".into(),
            sendmail: "/usr/sbin/sendmail".into(),
        }
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DomainArgs {
    pub account: String,
    pub name: String,
    /// Where mail for unknown addresses goes: "/dev/null" (dropped), "" (refused) or an
    /// address.
    pub catchall: String,
    /// Outgoing address of the domain's mail ("" = the server's default).
    #[serde(default)]
    pub ip: String,
    #[serde(default)]
    pub suspended: bool,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DomainRemoveArgs {
    pub account: String,
    pub name: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct BoxArgs {
    pub account: String,
    pub address: String,
    /// Dovecot password hash ({CRAM-MD5}…); the agent never sees the password.
    pub hash: String,
    /// 0 = no limit
    pub quota_mb: u64,
    /// The mailbox, its domain or its account is suspended: mail to it is refused and it
    /// cannot sign in.
    #[serde(default)]
    pub suspended: bool,
    /// Copies of incoming mail go to these addresses.
    #[serde(default)]
    pub forwards: Vec<String>,
    /// With forwards: keep a copy in the mailbox too (the panel's "dontsave" off).
    #[serde(default = "yes")]
    pub keep: bool,
    /// Other local parts of the same domain that deliver to this mailbox.
    #[serde(default)]
    pub aliases: Vec<String>,
}

fn yes() -> bool {
    true
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DkimArgs {
    pub name: String,
    /// RSA key size for a new key (1024, 2048 or 4096); an existing key is kept.
    #[serde(default = "dkim_bits")]
    pub bits: u32,
}

fn dkim_bits() -> u32 {
    2048
}

/// The selector the previous panel used and exim's transport falls back to.
pub const DKIM_SELECTOR: &str = "dkim";

/// The zone fragment the previous panel kept next to the key (opendkim's layout).
pub fn dkim_txt_file(domain: &str, public_b64: &str) -> String {
    let mut out = format!("{DKIM_SELECTOR}._domainkey\tIN\tTXT\t( \"v=DKIM1; k=rsa; s=email; \"\n");
    let p = format!("p={public_b64}");
    let mut rest = p.as_str();
    while !rest.is_empty() {
        let n = rest
            .len()
            .min(if rest.starts_with("p=") { 252 } else { 250 });
        let (chunk, tail) = rest.split_at(n);
        out += &format!("\t  \"{chunk}\"");
        rest = tail;
        if !rest.is_empty() {
            out.push('\n');
        }
    }
    out += &format!(" )  ; ----- DKIM key {DKIM_SELECTOR} for {domain}\n");
    out
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct BoxRemoveArgs {
    pub account: String,
    pub address: String,
}

/// A mailbox's local part as the panel allows it.
pub fn valid_local(l: &str) -> bool {
    !l.is_empty()
        && l.len() <= 64
        && !l.starts_with('.')
        && !l.ends_with('.')
        && !l.contains("..")
        && l.bytes().all(|c| {
            c.is_ascii_lowercase() || c.is_ascii_digit() || matches!(c, b'.' | b'-' | b'_' | b'+')
        })
}

fn split_address(a: &str) -> Result<(&str, &str), OpError> {
    match a.split_once('@') {
        Some((l, d)) if valid_local(l) && valid_domain(d, false) && d == d.to_lowercase() => {
            Ok((l, d))
        }
        _ => Err(invalid(format!("invalid address {a:?}"))),
    }
}

fn valid_hash(h: &str) -> bool {
    h.starts_with('{')
        && h.len() <= 512
        && h.bytes()
            .all(|c| c.is_ascii_graphic() && c != b':' && c != b',')
}

impl<S: Sys> Ops<S> {
    fn exim(&self, file: &str) -> PathBuf {
        Path::new(&self.cfg.mail.exim_dir).join(file)
    }

    fn exim_file(&self) -> NewFile {
        // without the user (a test, a node without exim) the agent's own ids
        let uid = (self.sys.uid_of(&self.cfg.mail.exim_user))
            .unwrap_or_else(|| unsafe { libc::geteuid() });
        let gid = (self.sys.gid_of(&self.cfg.mail.exim_user))
            .unwrap_or_else(|| unsafe { libc::getegid() });
        NewFile {
            uid,
            gid,
            mode: 0o600,
        }
    }

    fn dovecot_file(&self) -> NewFile {
        NewFile {
            uid: unsafe { libc::geteuid() },
            gid: (self.sys.gid_of(&self.cfg.mail.dovecot_group))
                .unwrap_or_else(|| unsafe { libc::getegid() }),
            mode: 0o640,
        }
    }

    fn mail_dir(&self, account: &str, parts: &[&str]) -> PathBuf {
        let mut p = self.home_of(account).join("email");
        for part in parts {
            p.push(part);
        }
        p
    }

    /// mkdir as the account, one level at a time so each new level gets the mode.
    fn mkdirs_as(&self, account: &str, dirs: &[PathBuf]) -> Result<(), OpError> {
        for d in dirs {
            if std::fs::symlink_metadata(d).is_ok_and(|m| m.is_dir()) {
                continue;
            }
            let d = d.display().to_string();
            self.sys.run(
                &[
                    &self.cfg.web.runuser,
                    "-u",
                    account,
                    "--",
                    "/usr/bin/mkdir",
                    "-p",
                    "-m",
                    "0751",
                    "--",
                    &d,
                ],
                None,
            )?;
        }
        Ok(())
    }

    fn rm_as(&self, account: &str, dir: &Path) -> Result<(), OpError> {
        if std::fs::symlink_metadata(dir).is_err() {
            return Ok(());
        }
        let d = dir.display().to_string();
        self.sys.run(
            &[
                &self.cfg.web.runuser,
                "-u",
                account,
                "--",
                "/usr/bin/rm",
                "-rf",
                "--one-file-system",
                "--",
                &d,
            ],
            None,
        )?;
        Ok(())
    }

    fn domain_known(&self, name: &str) -> Result<bool, OpError> {
        Ok(maps::read(&self.exim("domains"))?
            .iter()
            .any(|l| maps::key(l).eq_ignore_ascii_case(name)))
    }

    pub(crate) fn mail_domain_set(&self, a: DomainArgs) -> OpResult {
        let u = self.must(&a.account)?;
        if !valid_domain(&a.name, false) || a.name != a.name.to_lowercase() {
            return Err(invalid(format!("invalid domain {:?}", a.name)));
        }
        if !(a.catchall.is_empty() || a.catchall == "/dev/null" || valid_email(&a.catchall)) {
            return Err(invalid("catchall must be /dev/null, empty or an address"));
        }
        if !a.ip.is_empty() && a.ip.parse::<std::net::IpAddr>().is_err() {
            return Err(invalid(format!("invalid ip {:?}", a.ip)));
        }
        let _g = maps::LOCK.lock().unwrap();
        self.mkdirs_as(
            &u.name,
            &[
                self.mail_dir(&u.name, &[]),
                self.mail_dir(&u.name, &[&a.name]),
            ],
        )?;
        let suspended = if a.suspended { "yes" } else { "no" };
        let line = format!("{0}:{0}:{1}:{suspended}", a.name, clean(&a.catchall)?);
        edit(&self.exim("domains"), self.exim_file(), |l| {
            upsert(l, &a.name, line)
        })?;
        edit(&self.exim("domainips"), self.exim_file(), |l| {
            if a.ip.is_empty() {
                remove(l, &a.name)
            } else {
                upsert(l, &a.name, format!("{}:{}", a.name, a.ip))
            }
        })?;
        Ok(json!({}))
    }

    /// Removes the domain, every mailbox and alias in it, its DKIM key and its mail.
    pub(crate) fn mail_domain_remove(&self, a: DomainRemoveArgs) -> OpResult {
        let u = self.must(&a.account)?;
        if !valid_domain(&a.name, false) {
            return Err(invalid(format!("invalid domain {:?}", a.name)));
        }
        let _g = maps::LOCK.lock().unwrap();
        let in_domain = |l: &String| {
            maps::key(l)
                .rsplit_once('@')
                .is_some_and(|(_, d)| d.eq_ignore_ascii_case(&a.name))
        };
        // mailboxes first: a mailbox whose domain is gone would still sign in
        edit(
            Path::new(&self.cfg.mail.dovecot_passwd),
            self.dovecot_file(),
            |l| l.retain(|x| !in_domain(x)),
        )?;
        for f in ["passwd", "aliases"] {
            edit(&self.exim(f), self.exim_file(), |l| {
                l.retain(|x| !in_domain(x))
            })?;
        }
        for f in ["domainips", "domains"] {
            edit(&self.exim(f), self.exim_file(), |l| remove(l, &a.name))?;
        }
        for ext in ["private", "txt"] {
            let p = self.exim("ssl").join(format!("{}.{ext}", a.name));
            if std::fs::symlink_metadata(&p).is_ok_and(|m| m.is_file()) {
                std::fs::remove_file(&p).map_err(|e| failed(format!("{}: {e}", p.display())))?;
            }
        }
        self.rm_as(&u.name, &self.mail_dir(&u.name, &[&a.name]))?;
        Ok(json!({}))
    }

    /// The domain's DKIM key: made once (the private key never leaves the node), and the
    /// TXT record value to publish under <selector>._domainkey.<domain>.
    pub(crate) fn mail_dkim(&self, a: DkimArgs) -> OpResult {
        if !valid_domain(&a.name, false) || a.name != a.name.to_lowercase() {
            return Err(invalid(format!("invalid domain {:?}", a.name)));
        }
        if ![1024, 2048, 4096].contains(&a.bits) {
            return Err(invalid("bits: 1024, 2048 or 4096"));
        }
        let ossl = &self.cfg.web.openssl;
        let key_path = self.exim("ssl").join(format!("{}.private", a.name));
        let _g = maps::LOCK.lock().unwrap();
        let key = match std::fs::symlink_metadata(&key_path) {
            Ok(m) if m.is_file() => std::fs::read(&key_path)
                .map_err(|e| failed(format!("{}: {e}", key_path.display())))?,
            Ok(_) => return Err(failed(format!("{} is not a file", key_path.display()))),
            Err(_) => {
                let bits = format!("rsa_keygen_bits:{}", a.bits);
                let pem = self.sys.run(
                    &[ossl, "genpkey", "-algorithm", "RSA", "-pkeyopt", &bits],
                    None,
                )?;
                maps::write(&key_path, pem.as_bytes(), self.exim_file())?;
                pem.into_bytes()
            }
        };
        // the key travels on stdin, never in argv
        let public = self.sys.run(&[ossl, "pkey", "-pubout"], Some(&key))?;
        let b64: String = public
            .lines()
            .filter(|l| !l.starts_with("-----"))
            .collect::<Vec<_>>()
            .concat();
        if b64.is_empty() {
            return Err(failed("no public key"));
        }
        let txt_path = self.exim("ssl").join(format!("{}.txt", a.name));
        maps::write(
            &txt_path,
            dkim_txt_file(&a.name, &b64).as_bytes(),
            self.exim_file(),
        )?;
        Ok(json!({
            "selector": DKIM_SELECTOR,
            "txt": format!("v=DKIM1; k=rsa; s=email; p={b64}"),
        }))
    }

    pub(crate) fn mail_box_set(&self, a: BoxArgs) -> OpResult {
        let u = self.must(&a.account)?;
        let (local, domain) = split_address(&a.address)?;
        if !valid_hash(&a.hash) {
            return Err(invalid("hash is not a password scheme"));
        }
        if let Some(f) = a.forwards.iter().find(|f| !valid_email(f)) {
            return Err(invalid(format!("invalid forward {f:?}")));
        }
        if let Some(x) = a.aliases.iter().find(|x| !valid_local(x) || *x == local) {
            return Err(invalid(format!("invalid alias {x:?}")));
        }
        let _g = maps::LOCK.lock().unwrap();
        if !self.domain_known(domain)? {
            return Err(not_found(format!("no mail domain {domain}")));
        }
        // an alias may not take another mailbox's address
        let boxes = maps::read(&self.exim("passwd"))?;
        let aliases = maps::read(&self.exim("aliases"))?;
        for x in &a.aliases {
            let addr = format!("{x}@{domain}");
            let taken_by_box = boxes.iter().any(|l| maps::key(l) == addr);
            let taken_by_alias = aliases
                .iter()
                .any(|l| maps::key(l) == addr && !l.ends_with(&format!(":{}:fwd", a.address)));
            if taken_by_box || taken_by_alias {
                return Err(refused(format!("{addr} is in use")));
            }
        }
        let home = self.mail_dir(&u.name, &[domain, local]);
        self.mkdirs_as(
            &u.name,
            &[
                self.mail_dir(&u.name, &[]),
                self.mail_dir(&u.name, &[domain]),
                home.clone(),
            ],
        )?;
        let home = home.display().to_string();
        let suspended = if a.suspended { "yes" } else { "no" };
        let (uid, gid, q) = (u.uid, u.gid, a.quota_mb);
        edit(&self.exim("passwd"), self.exim_file(), |l| {
            upsert(
                l,
                &a.address,
                format!("{}:{uid}:{gid}:{q}:{home}:{suspended}", a.address),
            )
        })?;
        let mut targets = Vec::new();
        if a.keep || a.forwards.is_empty() {
            targets.push(a.address.clone());
        }
        targets.extend(a.forwards.iter().cloned());
        let own_alias = format!(":{}:fwd", a.address);
        edit(&self.exim("aliases"), self.exim_file(), |l| {
            l.retain(|x| !x.ends_with(&own_alias)); // its aliases are written anew
            upsert(
                l,
                &a.address,
                format!("{}:{}:user", a.address, targets.join(",")),
            );
            for x in &a.aliases {
                l.push(format!("{x}@{domain}:{}:fwd", a.address));
            }
        })?;
        // a suspended mailbox has no Dovecot line, so it cannot sign in
        let hash = &a.hash;
        edit(
            Path::new(&self.cfg.mail.dovecot_passwd),
            self.dovecot_file(),
            |l| {
                if a.suspended {
                    remove(l, &a.address)
                } else {
                    upsert(
                        l,
                        &a.address,
                        format!(
                            "{}:{hash}:{uid}:{gid}::{home}:::maildir:~/.maildir userdb_quota_rule=*:bytes={q}M",
                            a.address
                        ),
                    )
                }
            },
        )?;
        Ok(json!({}))
    }

    pub(crate) fn mail_box_remove(&self, a: BoxRemoveArgs) -> OpResult {
        let u = self.must(&a.account)?;
        let (local, domain) = split_address(&a.address)?;
        let _g = maps::LOCK.lock().unwrap();
        edit(
            Path::new(&self.cfg.mail.dovecot_passwd),
            self.dovecot_file(),
            |l| remove(l, &a.address),
        )?;
        edit(&self.exim("passwd"), self.exim_file(), |l| {
            remove(l, &a.address)
        })?;
        let own_alias = format!(":{}:fwd", a.address);
        edit(&self.exim("aliases"), self.exim_file(), |l| {
            remove(l, &a.address);
            l.retain(|x| !x.ends_with(&own_alias));
        })?;
        self.rm_as(&u.name, &self.mail_dir(&u.name, &[domain, local]))?;
        Ok(json!({}))
    }
}
