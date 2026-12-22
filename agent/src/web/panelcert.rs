//! The panel's own certificate (deploy/cutover: <panel_tls>/panel.crt with its chain, and
//! panel.key, 0600 root, served by nginx on the panel's port). anvisd renews it with its ACME
//! client: panel.cert.info says when it ends and which names it covers, panel.cert.install
//! puts a new one in place, keeping the old files until nginx accepts the new ones.

use super::cert::write_private;
use crate::ops::Ops;
use crate::proto::{OpResult, failed, invalid};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;
use std::fs;
use std::path::Path;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct InfoArgs {
    /// "due" when the certificate ends within this many days.
    #[serde(default = "thirty")]
    pub within_days: u32,
}

fn thirty() -> u32 {
    30
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct InstallArgs {
    pub cert: String,
    #[serde(default)]
    pub chain: String,
    pub key: String,
}

/// DNS names of `openssl x509 -ext subjectAltName` output.
fn san_names(out: &str) -> Vec<String> {
    out.split([',', '\n'])
        .filter_map(|p| p.trim().strip_prefix("DNS:"))
        .map(|n| n.trim().to_ascii_lowercase())
        .filter(|n| super::valid_domain(n, true))
        .collect()
}

impl<S: Sys> Ops<S> {
    fn panel_files(&self) -> (std::path::PathBuf, std::path::PathBuf) {
        let dir = Path::new(&self.cfg.web.panel_tls);
        (dir.join("panel.crt"), dir.join("panel.key"))
    }

    pub fn panel_cert_info(&self, a: InfoArgs) -> OpResult {
        if !(1..=90).contains(&a.within_days) {
            return Err(invalid("within_days: 1-90"));
        }
        let (crt, _) = self.panel_files();
        let Ok(pem) = fs::read_to_string(&crt) else {
            return Ok(json!({"present": false}));
        };
        let ossl = &self.cfg.web.openssl;
        let names = self
            .sys
            .run(
                &[ossl, "x509", "-noout", "-ext", "subjectAltName"],
                Some(pem.as_bytes()),
            )
            .map_err(|_| failed(format!("{}: not a readable certificate", crt.display())))?;
        // -checkend fails (exit 1) when the certificate ends within the time
        let secs = (u64::from(a.within_days) * 86_400).to_string();
        let due = self
            .sys
            .run(
                &[ossl, "x509", "-noout", "-checkend", &secs],
                Some(pem.as_bytes()),
            )
            .is_err();
        Ok(json!({"present": true, "due": due, "names": san_names(&names)}))
    }

    pub fn panel_cert_install(&self, a: InstallArgs) -> OpResult {
        self.check_cert_and_key(&a.cert, &a.chain, &a.key)?;
        let (crt, key) = self.panel_files();
        if !crt.exists() {
            // the panel's site is set up at cut-over: nothing to renew before
            return Err(invalid("no panel certificate to replace"));
        }
        let nl = |s: &str| {
            let s = s.trim();
            if s.is_empty() {
                String::new()
            } else {
                format!("{s}\n")
            }
        };
        // nginx takes the certificate with its chain in one file
        let full = format!("{}{}", nl(&a.cert), nl(&a.chain));
        let old_crt = fs::read(&crt).map_err(|e| failed(format!("{}: {e}", crt.display())))?;
        let old_key = fs::read(&key).map_err(|e| failed(format!("{}: {e}", key.display())))?;
        if old_crt == full.as_bytes() && old_key == nl(&a.key).as_bytes() {
            return Ok(json!({"changed": false}));
        }
        let restore = || {
            let _ = write_private(&key, &old_key);
            let _ = write_private(&crt, &old_crt);
        };
        write_private(&key, nl(&a.key).as_bytes())?;
        if let Err(e) = write_private(&crt, full.as_bytes()) {
            restore();
            return Err(e);
        }
        let w = &self.cfg.web;
        if let Err(e) = self.sys.run(&[&w.nginx, "-t"], None) {
            restore();
            return Err(failed(format!(
                "nginx refused the new certificate: {}",
                e.message
            )));
        }
        self.reload()?;
        Ok(json!({"changed": true}))
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn san() {
        assert_eq!(
            super::san_names(
                "X509v3 Subject Alternative Name: \n    DNS:Panel.Example.uz, DNS:*.example.uz, IP Address:1.2.3.4, DNS:bad name"
            ),
            vec!["panel.example.uz", "*.example.uz"]
        );
    }
}
