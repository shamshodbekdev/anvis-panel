//! FTP users: proftpd's AuthUserFile, one passwd-style line per user, in the previous
//! panel's layout (`name:crypt:uid:gid::home:/bin/false`). A user works with its
//! account's uid inside a directory of the account's home; a suspended user has no line.

use crate::maps::{self, NewFile, edit, remove, upsert};
use crate::ops::Ops;
use crate::proto::{OpResult, invalid, refused};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;
use std::path::{Component, Path};

#[derive(Clone, Debug)]
pub struct FtpConfig {
    pub passwd: String,
    /// Owner of a new passwd file (proftpd reads it after dropping to this user).
    pub owner: String,
}

impl Default for FtpConfig {
    fn default() -> Self {
        FtpConfig {
            passwd: "/etc/proftpd.passwd".into(),
            owner: "nobody".into(),
        }
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct UserArgs {
    pub account: String,
    pub name: String,
    /// crypt(3) hash ($6$…); the agent never sees the password.
    pub hash: String,
    /// Directory inside the account's home, as the panel shows it ("/www/site.uz").
    pub home: String,
    #[serde(default)]
    pub suspended: bool,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct RemoveArgs {
    pub account: String,
    pub name: String,
}

/// FTP user names: 2-32 lower-case letters, digits, '.', '_', '-'; a letter or digit first.
pub fn valid_ftp_name(n: &str) -> bool {
    (2..=32).contains(&n.len())
        && n.bytes()
            .next()
            .is_some_and(|c| c.is_ascii_lowercase() || c.is_ascii_digit())
        && n.bytes().all(|c| {
            c.is_ascii_lowercase() || c.is_ascii_digit() || matches!(c, b'.' | b'_' | b'-')
        })
}

fn valid_crypt(h: &str) -> bool {
    h.starts_with('$') && h.len() <= 256 && h.bytes().all(|c| c.is_ascii_graphic() && c != b':')
}

/// "/www/site.uz" -> "www/site.uz": plain names only, no "..", no empty parts.
fn relative_home(home: &str) -> Option<String> {
    if home.len() > 1024 || home.contains(['\n', '\r', '\0', ':']) {
        return None;
    }
    let mut parts = Vec::new();
    for c in Path::new(home.trim_start_matches('/')).components() {
        match c {
            Component::Normal(p) => parts.push(p.to_str()?.to_owned()),
            Component::CurDir => {}
            _ => return None,
        }
    }
    Some(parts.join("/"))
}

impl<S: Sys> Ops<S> {
    fn ftp_file(&self) -> NewFile {
        NewFile {
            uid: (self.sys.uid_of(&self.cfg.ftp.owner))
                .unwrap_or_else(|| unsafe { libc::geteuid() }),
            gid: (self.sys.gid_of(&self.cfg.ftp.owner))
                .unwrap_or_else(|| unsafe { libc::getegid() }),
            mode: 0o640,
        }
    }

    pub(crate) fn ftp_user_set(&self, a: UserArgs) -> OpResult {
        let u = self.must(&a.account)?;
        if !valid_ftp_name(&a.name) {
            return Err(invalid(format!("invalid FTP user name {:?}", a.name)));
        }
        if !valid_crypt(&a.hash) {
            return Err(invalid("hash is not a crypt(3) hash"));
        }
        let rel = relative_home(&a.home)
            .ok_or_else(|| invalid("home: a directory inside the account's home"))?;
        let data = self.home_of(&u.name);
        let home = if rel.is_empty() {
            data.clone()
        } else {
            data.join(&rel)
        };
        let path = Path::new(&self.cfg.ftp.passwd);
        let _g = maps::LOCK.lock().unwrap();
        // names are not prefixed, so one account must not take over another's user
        let uid = u.uid.to_string();
        if maps::read(path)?
            .iter()
            .any(|l| maps::key(l) == a.name && l.split(':').nth(2).is_some_and(|x| x != uid))
        {
            return Err(refused(format!(
                "FTP user {} belongs to another account",
                a.name
            )));
        }
        if !std::fs::symlink_metadata(&home).is_ok_and(|m| m.is_dir()) {
            let h = home.display().to_string();
            // made as the account: a planted symlink cannot redirect it
            self.sys.run(
                &[
                    &self.cfg.web.runuser,
                    "-u",
                    &u.name,
                    "--",
                    "/usr/bin/mkdir",
                    "-p",
                    "--",
                    &h,
                ],
                None,
            )?;
        }
        let line = format!(
            "{}:{}:{}:{}::{}:/bin/false",
            a.name,
            a.hash,
            u.uid,
            u.gid,
            home.display()
        );
        edit(path, self.ftp_file(), |l| {
            if a.suspended {
                remove(l, &a.name)
            } else {
                upsert(l, &a.name, line)
            }
        })?;
        Ok(json!({}))
    }

    pub(crate) fn ftp_user_remove(&self, a: RemoveArgs) -> OpResult {
        let u = self.must(&a.account)?;
        if !valid_ftp_name(&a.name) {
            return Err(invalid(format!("invalid FTP user name {:?}", a.name)));
        }
        let path = Path::new(&self.cfg.ftp.passwd);
        let _g = maps::LOCK.lock().unwrap();
        let uid = u.uid.to_string();
        edit(path, self.ftp_file(), |l| {
            // only this account's user of that name
            l.retain(|x| !(maps::key(x) == a.name && x.split(':').nth(2) == Some(uid.as_str())))
        })?;
        Ok(json!({}))
    }
}
