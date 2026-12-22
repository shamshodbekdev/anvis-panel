//! cert.selfsigned: a self-signed certificate for a site, the stand-in a new HTTPS site
//! gets until a real one is issued. Files <cert_dir>/<account>/<name>.{crt,key}, 0600 root,
//! as hosting nodes keep them.

use super::{valid_domain, valid_file_name};
use crate::ops::Ops;
use crate::proto::{OpResult, failed, invalid};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;
use std::fs;
use std::os::unix::fs::{DirBuilderExt, PermissionsExt};
use std::path::Path;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SelfSignedArgs {
    pub account: String,
    /// Certificate name (file name without extension).
    pub name: String,
    /// Names the certificate covers; the first is its subject.
    pub names: Vec<String>,
    #[serde(default = "default_days")]
    pub days: u32,
}

fn default_days() -> u32 {
    365
}

impl<S: Sys> Ops<S> {
    pub fn cert_selfsigned(&self, a: SelfSignedArgs) -> OpResult {
        if !valid_file_name(&a.name) {
            return Err(invalid("name: invalid certificate name"));
        }
        if a.names.is_empty()
            || a.names.len() > 100
            || !a.names.iter().all(|n| valid_domain(n, true))
        {
            return Err(invalid("names: 1–100 domain names"));
        }
        if !(1..=3650).contains(&a.days) {
            return Err(invalid("days: 1–3650"));
        }
        self.check_owner(&a.account)?;
        let dir = Path::new(&self.cfg.web.cert_dir).join(&a.account);
        let crt = dir.join(format!("{}.crt", a.name));
        let key = dir.join(format!("{}.key", a.name));
        let is_file = |p: &Path| {
            fs::symlink_metadata(p)
                .map(|m| m.is_file())
                .unwrap_or(false)
        };
        if is_file(&crt) && is_file(&key) {
            return Ok(json!({"created": false}));
        }
        fs::DirBuilder::new()
            .recursive(true)
            .mode(0o700)
            .create(&dir)
            .map_err(|e| failed(format!("mkdir {}: {e}", dir.display())))?;

        let tmp_key = dir.join(format!(".{}.key.anvis-tmp", a.name));
        let tmp_crt = dir.join(format!(".{}.crt.anvis-tmp", a.name));
        let _ = fs::remove_file(&tmp_key);
        let _ = fs::remove_file(&tmp_crt);
        let san = a
            .names
            .iter()
            .map(|n| format!("DNS:{n}"))
            .collect::<Vec<_>>()
            .join(",");
        let (subj, san, days) = (
            format!("/CN={}", a.names[0]),
            format!("subjectAltName={san}"),
            a.days.to_string(),
        );
        let (k, c) = (tmp_key.display().to_string(), tmp_crt.display().to_string());
        let res = self.sys.run(
            &[
                &self.cfg.web.openssl,
                "req",
                "-x509",
                "-newkey",
                "rsa:2048",
                "-sha256",
                "-nodes",
                "-days",
                &days,
                "-subj",
                &subj,
                "-addext",
                &san,
                "-keyout",
                &k,
                "-out",
                &c,
            ],
            None,
        );
        let finish = res.and_then(|_| {
            for (tmp, dst) in [(&tmp_key, &key), (&tmp_crt, &crt)] {
                fs::set_permissions(tmp, fs::Permissions::from_mode(0o600))
                    .and_then(|_| fs::rename(tmp, dst))
                    .map_err(|e| failed(format!("{}: {e}", dst.display())))?;
            }
            Ok(())
        });
        if let Err(e) = finish {
            let _ = fs::remove_file(&tmp_key);
            let _ = fs::remove_file(&tmp_crt);
            return Err(e);
        }
        Ok(json!({"created": true}))
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct InstallArgs {
    pub account: String,
    pub name: String,
    /// The certificate (one PEM block).
    pub cert: String,
    /// Intermediate certificates (PEM blocks), "" for none.
    #[serde(default)]
    pub chain: String,
    /// The private key (one PEM block).
    pub key: String,
}

/// The PEM blocks of text with their labels; None if anything else is in it.
fn pem_blocks(text: &str) -> Option<Vec<&str>> {
    let mut out = Vec::new();
    let mut lines = text.lines().map(str::trim_end).filter(|l| !l.is_empty());
    while let Some(begin) = lines.next() {
        let label = begin.strip_prefix("-----BEGIN ")?.strip_suffix("-----")?;
        let end = format!("-----END {label}-----");
        let mut body = 0;
        loop {
            let l = lines.next()?;
            if l == end {
                break;
            }
            if l.len() > 76
                || !l
                    .bytes()
                    .all(|c| c.is_ascii_alphanumeric() || b"+/=".contains(&c))
            {
                return None;
            }
            body += 1;
        }
        if body == 0 {
            return None;
        }
        out.push(label);
    }
    Some(out)
}

impl<S: Sys> Ops<S> {
    /// cert.install: a certificate issued elsewhere (Let's Encrypt, an upload) as the
    /// node keeps them: <name>.crt (the certificate), <name>.crtca (with the chain, when
    /// there is one) and <name>.key, 0600 root. The key must belong to the certificate.
    /// Sites using the certificate are reloaded when its files change.
    pub fn cert_install(&self, a: InstallArgs) -> OpResult {
        if !valid_file_name(&a.name) {
            return Err(invalid("name: invalid certificate name"));
        }
        self.check_cert_and_key(&a.cert, &a.chain, &a.key)?;
        self.check_owner(&a.account)?;
        self.install_files(&a)
    }

    /// The certificate is one PEM certificate, the chain PEM certificates, the key one
    /// private key that belongs to the certificate.
    pub(crate) fn check_cert_and_key(
        &self,
        cert: &str,
        chain: &str,
        key: &str,
    ) -> Result<(), crate::proto::OpError> {
        if cert.len() + chain.len() + key.len() > 64 * 1024 {
            return Err(invalid("certificate too large"));
        }
        let ok = |t: &str, labels: &[&str], max: usize| {
            pem_blocks(t).is_some_and(|b| b.len() <= max && b.iter().all(|l| labels.contains(l)))
        };
        if !ok(cert, &["CERTIFICATE"], 1) || pem_blocks(cert).is_none_or(|b| b.is_empty()) {
            return Err(invalid("cert: one PEM certificate"));
        }
        if !ok(chain, &["CERTIFICATE"], 8) {
            return Err(invalid("chain: PEM certificates only"));
        }
        let keys = ["RSA PRIVATE KEY", "PRIVATE KEY", "EC PRIVATE KEY"];
        if !ok(key, &keys, 1) || pem_blocks(key).is_none_or(|b| b.is_empty()) {
            return Err(invalid("key: one PEM private key"));
        }
        // the key travels on stdin, never in argv
        let ossl = &self.cfg.web.openssl;
        let from_cert = self
            .sys
            .run(&[ossl, "x509", "-noout", "-pubkey"], Some(cert.as_bytes()))
            .map_err(|_| invalid("cert: not a readable certificate"))?;
        let from_key = self
            .sys
            .run(&[ossl, "pkey", "-pubout"], Some(key.as_bytes()))
            .map_err(|_| invalid("key: not a readable private key"))?;
        if from_cert.trim().is_empty() || from_cert.trim() != from_key.trim() {
            return Err(invalid("key: does not belong to the certificate"));
        }
        Ok(())
    }

    fn install_files(&self, a: &InstallArgs) -> OpResult {
        let dir = Path::new(&self.cfg.web.cert_dir).join(&a.account);
        fs::DirBuilder::new()
            .recursive(true)
            .mode(0o700)
            .create(&dir)
            .map_err(|e| failed(format!("mkdir {}: {e}", dir.display())))?;
        let nl = |s: &str| {
            let s = s.trim();
            if s.is_empty() {
                String::new()
            } else {
                format!("{s}\n")
            }
        };
        let (cert, chain, key) = (nl(&a.cert), nl(&a.chain), nl(&a.key));
        let with_chain = (!chain.is_empty()).then(|| format!("{cert}{chain}"));
        let mut changed = false;
        // the key first: a certificate never sits next to a key that is not its own
        // longer than the two renames
        for (ext, text) in [
            ("key", Some(key)),
            ("crt", Some(cert)),
            ("crtca", with_chain),
        ] {
            let path = dir.join(format!("{}.{ext}", a.name));
            let before = fs::read(&path).ok();
            match text {
                Some(t) if before.as_deref() != Some(t.as_bytes()) => {
                    write_private(&path, t.as_bytes())?;
                    changed = true;
                }
                None if before.is_some() => {
                    fs::remove_file(&path)
                        .map_err(|e| failed(format!("remove {}: {e}", path.display())))?;
                    changed = true;
                }
                _ => {}
            }
        }
        if changed {
            self.reload()?;
        }
        Ok(json!({"changed": changed}))
    }
}

/// Writes a file 0600 through a temporary name, so readers see the old or the new file.
pub(crate) fn write_private(path: &Path, data: &[u8]) -> Result<(), crate::proto::OpError> {
    use std::io::Write;
    use std::os::unix::fs::OpenOptionsExt;
    let name = path.file_name().unwrap_or_default().to_string_lossy();
    let tmp = path.with_file_name(format!(".{name}.anvis-tmp"));
    let _ = fs::remove_file(&tmp);
    let res = fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&tmp)
        .and_then(|mut f| {
            f.set_permissions(fs::Permissions::from_mode(0o600))?;
            f.write_all(data)?;
            f.sync_all()
        })
        .and_then(|_| fs::rename(&tmp, path));
    if let Err(e) = res {
        let _ = fs::remove_file(&tmp);
        return Err(failed(format!("{}: {e}", path.display())));
    }
    Ok(())
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DeleteArgs {
    pub account: String,
    pub name: String,
}

impl<S: Sys> Ops<S> {
    /// cert.delete: removes a certificate's files, unless a site of the account still
    /// names them (the servers would no longer load).
    pub fn cert_delete(&self, a: DeleteArgs) -> OpResult {
        if !valid_file_name(&a.name) {
            return Err(invalid("name: invalid certificate name"));
        }
        self.check_owner(&a.account)?;
        let dir = Path::new(&self.cfg.web.cert_dir).join(&a.account);
        let w = &self.cfg.web;
        for vhosts in [&w.nginx_vhosts, &w.apache_vhosts] {
            let Ok(list) = fs::read_dir(Path::new(vhosts).join(&a.account)) else {
                continue;
            };
            for e in list.flatten() {
                let text = fs::read_to_string(e.path()).unwrap_or_default();
                if ["crt", "crtca", "key"]
                    .iter()
                    .any(|ext| text.contains(&format!("{}/{}.{ext}", dir.display(), a.name)))
                {
                    return Err(crate::proto::refused(format!(
                        "{} is used by {}",
                        a.name,
                        e.file_name().to_string_lossy()
                    )));
                }
            }
        }
        let mut deleted = false;
        for ext in ["crt", "crtca", "key"] {
            let p = dir.join(format!("{}.{ext}", a.name));
            if fs::symlink_metadata(&p).is_ok() {
                fs::remove_file(&p).map_err(|e| failed(format!("remove {}: {e}", p.display())))?;
                deleted = true;
            }
        }
        Ok(json!({"deleted": deleted}))
    }
}
