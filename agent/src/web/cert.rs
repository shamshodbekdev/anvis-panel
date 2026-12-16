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
