//! Web sites: the typed description of one site that the control plane sends, and the
//! rules every value must pass before the agent renders anything from it.
//!
//! The agent never accepts configuration text. A web server configuration can run
//! programs as root (Apache's piped logs, for one), so the only input is this closed
//! structure of plain values, each checked against a strict pattern; the templates that
//! turn it into configuration live here, in the agent.

pub mod apache;
pub mod apply;
pub mod cert;
pub mod nginx;
pub mod panelcert;
pub mod traffic;

use crate::ops::valid_name;
use crate::proto::{OpError, invalid};
use serde::Deserialize;
use std::net::IpAddr;

/// One web site, as the control plane wants it.
#[derive(Debug, Clone, Deserialize, PartialEq)]
#[serde(deny_unknown_fields)]
pub struct Site {
    /// Owner account (system user).
    pub account: String,
    /// Main domain name, ASCII (IDN in punycode), lower case.
    pub name: String,
    /// Other names the site answers to (www.<name> included when wanted).
    #[serde(default)]
    pub aliases: Vec<String>,
    /// Document root relative to the account's data directory, e.g. "www/example.uz".
    pub docroot: String,
    /// Addresses the site listens on; empty means the node's default address.
    #[serde(default)]
    pub ips: Vec<String>,
    /// Address used in ServerAdmin and as the PHP mail sender.
    pub email: String,
    /// false: the site answers with the "disabled" page.
    pub active: bool,
    pub backend: Backend,
    /// TLS certificate; none means plain HTTP only.
    #[serde(default)]
    pub tls: Option<Tls>,
    /// Plain HTTP requests are redirected to HTTPS (needs tls).
    #[serde(default)]
    pub https_redirect: bool,
    /// Send Strict-Transport-Security (needs tls).
    #[serde(default)]
    pub hsts: bool,
    #[serde(default)]
    pub www_redirect: WwwRedirect,
    /// nginx gzip level 1–9; none turns compression off.
    #[serde(default)]
    pub gzip_level: Option<u8>,
    /// Browser cache time for static files, e.g. "7d", "24h"; none sends no Expires.
    #[serde(default)]
    pub expires: Option<String>,
    /// File extensions nginx serves itself (regex atoms such as "jpe?g", "bz2?").
    #[serde(default)]
    pub static_ext: Vec<String>,
    /// Rate limit for dynamic requests, per client: one of RATE_TIERS requests per second
    /// (each tier is a limit_req zone the node defines once).
    #[serde(default)]
    pub rate_limit: Option<u32>,
}

#[derive(Debug, Clone, Deserialize, PartialEq)]
#[serde(tag = "kind", rename_all = "snake_case", deny_unknown_fields)]
pub enum Backend {
    /// Only files: nginx serves everything.
    Static,
    /// PHP through Apache: `version` is the handler suffix ("74", "84") or "native".
    Php {
        version: String,
        handler: PhpHandler,
    },
    /// An application listening on a unix socket in the account's data directory
    /// (data/python/<socket>.sock), proxied by nginx.
    App { socket: u16 },
    /// An app in the account's container (anvis-init) on <home>/.anvis/run/<app>.sock.
    ContainerApp { app: String },
}

#[derive(Debug, Clone, Copy, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum PhpHandler {
    /// mod_lsapi (application/x-lsphpNN).
    Lsapi,
    /// PHP-FPM pool of the account, through mod_proxy_fcgi.
    Fpm,
    /// PHP-FPM of the version in the account's container (anvis-init), on its socket in the
    /// home: <home>/.anvis/run/php<version>.sock ("native" is 8.3).
    Container,
}

/// The default PHP of a container ("native" sites): the image's /usr/local/bin/php.
pub const CONTAINER_NATIVE_PHP: &str = "83";

#[derive(Debug, Clone, Deserialize, PartialEq)]
#[serde(deny_unknown_fields)]
pub struct Tls {
    /// Certificate name: files <cert_dir>/<account>/<cert>.{crt,crtca,key}.
    pub cert: String,
    /// The certificate file has the chain appended (.crtca) rather than alone (.crt).
    #[serde(default)]
    pub chain: bool,
}

#[derive(Debug, Clone, Copy, Default, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum WwwRedirect {
    #[default]
    None,
    /// www.<name> → <name>
    FromWww,
    /// <name> → www.<name>
    ToWww,
}

/// Requests per second a site's rate limit may be set to: nginx needs a zone per rate,
/// declared once per node (see nginx::limit_zones).
pub const RATE_TIERS: &[u32] = &[5, 10, 25, 50, 100, 250];

/// Node-wide settings the templates need.
#[derive(Debug, Clone)]
pub struct WebConfig {
    pub home_base: String,
    /// Default listen address of nginx (when a site names none) and of Apache.
    pub default_ip: String,
    /// Address and port Apache listens on behind nginx.
    pub backend_ip: String,
    pub backend_port: u16,
    pub https_port: u16,
    pub log_dir: String,
    pub cert_dir: String,
    /// The panel's own certificate and key (panel.crt, panel.key), set up at cut-over.
    pub panel_tls: String,
    /// nginx's traffic log (web.traffic): `$server_name $request_length $bytes_sent` lines.
    pub traffic_log: String,
    /// One logrotate file per site (logrotate.conf includes the directory); none: not written.
    pub logrotate_dir: Option<String>,
    /// Written into TLS servers when the file exists on the node.
    pub dhparam: Option<String>,
    pub nginx_vhosts: String,
    pub apache_vhosts: String,
    /// Where nginx keeps per-site and per-account include directories.
    pub nginx_etc: String,
    pub apache_etc: String,
    /// Directory of the PHP-FPM pool sockets (<dir>/<account>.sock).
    pub fpm_socket_dir: String,
    /// The nginx program (checks with -t, reloads with -s reload).
    pub nginx: String,
    /// The Apache program; none on nodes that serve PHP without Apache.
    pub apache: Option<String>,
    pub runuser: String,
    pub openssl: String,
    pub nginx_pid: String,
    pub apache_pid: String,
    /// How long a reload waits for other changes to share it.
    pub reload_delay_ms: u64,
    /// How long a reload may take before it counts as failed.
    pub reload_wait_ms: u64,
}

impl Default for WebConfig {
    fn default() -> Self {
        WebConfig {
            home_base: "/var/www".into(),
            default_ip: "0.0.0.0".into(),
            backend_ip: "127.0.0.1".into(),
            backend_port: 8080,
            https_port: 443,
            log_dir: "/var/www/httpd-logs".into(),
            cert_dir: "/var/www/httpd-cert".into(),
            panel_tls: "/etc/anvis/tls".into(),
            traffic_log: "/var/log/nginx/anvis-traffic.log".into(),
            logrotate_dir: Some("/etc/logrotate.d/web".into()),
            dhparam: None,
            nginx_vhosts: "/etc/nginx/vhosts".into(),
            apache_vhosts: "/etc/httpd/conf/vhosts".into(),
            nginx_etc: "/etc/nginx".into(),
            apache_etc: "/etc/httpd/conf".into(),
            fpm_socket_dir: "/run/php-fpm".into(),
            nginx: "/usr/sbin/nginx".into(),
            apache: Some("/usr/sbin/httpd".into()),
            runuser: "/usr/sbin/runuser".into(),
            openssl: "/usr/bin/openssl".into(),
            nginx_pid: "/run/nginx.pid".into(),
            apache_pid: "/run/httpd/httpd.pid".into(),
            reload_delay_ms: 200,
            reload_wait_ms: 10_000,
        }
    }
}

/// A DNS name as it may appear in a server name: ASCII labels of letters, digits and
/// hyphens (not at either end), at least two labels, at most 253 characters. A leading
/// "*." (wildcard alias) is allowed only where `wildcard` is true.
pub fn valid_domain(d: &str, wildcard: bool) -> bool {
    let d = match d.strip_prefix("*.") {
        Some(rest) if wildcard => rest,
        _ => d,
    };
    if d.is_empty() || d.len() > 253 || !d.contains('.') {
        return false;
    }
    d.split('.').all(|l| {
        let b = l.as_bytes();
        !b.is_empty()
            && b.len() <= 63
            && b.iter()
                .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || *c == b'-')
            && b[0] != b'-'
            && b[b.len() - 1] != b'-'
    })
}

/// A path below the account's data directory: relative, plain segments only.
pub fn valid_docroot(p: &str) -> bool {
    !p.is_empty()
        && p.len() <= 512
        && !p.starts_with('/')
        && p.split('/').all(|s| {
            !s.is_empty()
                && s != "."
                && s != ".."
                && s.bytes()
                    .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b'-' | b'_'))
        })
}

/// A file name: letters, digits, '.', '-', '_'; not starting with '.'.
pub fn valid_file_name(n: &str) -> bool {
    !n.is_empty()
        && n.len() <= 200
        && !n.starts_with('.')
        && n.bytes()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b'-' | b'_'))
}

pub fn valid_email(e: &str) -> bool {
    match e.split_once('@') {
        Some((local, domain)) => {
            !local.is_empty()
                && local.len() <= 64
                && local
                    .bytes()
                    .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b'-' | b'_' | b'+'))
                && valid_domain(domain, false)
        }
        None => false,
    }
}

/// "7d", "24h", "30m", "1y", "max": nginx `expires` values without anything else.
fn valid_expires(e: &str) -> bool {
    if e == "max" || e == "epoch" {
        return true;
    }
    let (num, unit) = e.split_at(e.len().saturating_sub(1));
    !num.is_empty()
        && num.len() <= 6
        && num.bytes().all(|c| c.is_ascii_digit())
        && matches!(unit, "s" | "m" | "h" | "d" | "w" | "M" | "y")
}

/// One alternative of the static-files regex: letters, digits and the '?' quantifier.
fn valid_ext(x: &str) -> bool {
    !x.is_empty()
        && x.len() <= 16
        && x.as_bytes()[0].is_ascii_alphanumeric()
        && x.bytes()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'?')
}

fn valid_php_version(v: &str) -> bool {
    v == "native" || (!v.is_empty() && v.len() <= 3 && v.bytes().all(|c| c.is_ascii_digit()))
}

impl Site {
    /// Checks every value; the templates may then put them into configuration as-is.
    pub fn validate(&self) -> Result<(), OpError> {
        if !valid_name(&self.account) {
            return Err(invalid("account: invalid name"));
        }
        if !valid_domain(&self.name, false) {
            return Err(invalid("name: not a valid domain name"));
        }
        if self.aliases.len() > 100 {
            return Err(invalid("aliases: at most 100"));
        }
        for a in &self.aliases {
            if !valid_domain(a, true) {
                return Err(invalid(format!(
                    "aliases: {a:?} is not a valid domain name"
                )));
            }
            if *a == self.name {
                return Err(invalid("aliases: must not repeat the site name"));
            }
        }
        if !valid_docroot(&self.docroot) {
            return Err(invalid("docroot: must be a plain relative path"));
        }
        if self.ips.len() > 8 {
            return Err(invalid("ips: at most 8"));
        }
        for ip in &self.ips {
            if ip.parse::<IpAddr>().is_err() {
                return Err(invalid(format!("ips: {ip:?} is not an IP address")));
            }
        }
        if !valid_email(&self.email) {
            return Err(invalid("email: invalid address"));
        }
        match &self.backend {
            Backend::Static => {}
            Backend::Php { version, .. } => {
                if !valid_php_version(version) {
                    return Err(invalid("backend.version: digits or \"native\""));
                }
            }
            Backend::App { socket } => {
                if *socket > 999 {
                    return Err(invalid("backend.socket: 0–999"));
                }
            }
            Backend::ContainerApp { app } => {
                if !crate::container::valid_app_name(app) {
                    return Err(invalid("backend.app: an app's name"));
                }
            }
        }
        match &self.tls {
            Some(t) if !valid_file_name(&t.cert) => return Err(invalid("tls.cert: invalid name")),
            None if self.https_redirect || self.hsts => {
                return Err(invalid("https_redirect and hsts need tls"));
            }
            _ => {}
        }
        if let Some(l) = self.gzip_level
            && !(1..=9).contains(&l)
        {
            return Err(invalid("gzip_level: 1–9"));
        }
        if let Some(e) = &self.expires
            && !valid_expires(e)
        {
            return Err(invalid("expires: like 7d, 24h or max"));
        }
        if self.static_ext.len() > 64 || !self.static_ext.iter().all(|x| valid_ext(x)) {
            return Err(invalid("static_ext: letters, digits and '?' only"));
        }
        if let Some(r) = self.rate_limit
            && !RATE_TIERS.contains(&r)
        {
            return Err(invalid(format!("rate_limit: one of {RATE_TIERS:?}")));
        }
        Ok(())
    }

    /// Every name of the site, main name first.
    pub fn names(&self) -> Vec<&str> {
        std::iter::once(self.name.as_str())
            .chain(self.aliases.iter().map(String::as_str))
            .collect()
    }
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use serde_json::json;

    /// A typical PHP site with TLS, as most sites on a node look.
    pub fn php_site() -> Site {
        serde_json::from_value(json!({
            "account": "u1", "name": "example.uz", "aliases": ["www.example.uz"],
            "docroot": "www/example.uz", "ips": ["192.0.2.10"], "email": "webmaster@example.uz",
            "active": true, "backend": {"kind": "php", "version": "74", "handler": "lsapi"},
            "tls": {"cert": "example.uz_le1", "chain": true}, "https_redirect": true,
            "gzip_level": 5, "expires": "7d",
            "static_ext": ["jpg", "jpeg", "gif", "png", "svg", "js", "css", "mp3", "ogg", "mpe?g",
                           "avi", "zip", "gz", "bz2?", "rar", "swf", "webp", "woff", "woff2"]
        }))
        .unwrap()
    }

    #[test]
    fn typical_site_is_valid() {
        php_site().validate().unwrap();
    }

    #[test]
    fn unknown_fields_are_refused() {
        let mut v = serde_json::to_value(json!({"account":"u1","name":"a.uz","docroot":"www/a.uz",
            "email":"a@a.uz","active":true,"backend":{"kind":"static"}}))
        .unwrap();
        assert!(serde_json::from_value::<Site>(v.clone()).is_ok());
        v["extra_config"] = json!("include /etc/shadow;");
        assert!(serde_json::from_value::<Site>(v).is_err());
    }

    #[test]
    fn domains() {
        for ok in [
            "a.uz",
            "xn--80ak6aa92e.com",
            "a-b.c-d.uz",
            "1.2.3.example.com",
        ] {
            assert!(valid_domain(ok, false), "{ok}");
        }
        for bad in [
            "", "uz", "-a.uz", "a-.uz", "a..uz", "A.uz", "a.uz.", "a_b.uz", "a.uz;", "a.uz\n",
            "a.uz{", "*.a.uz", "a.uz/x", "a uz.com", "ä.uz",
        ] {
            assert!(!valid_domain(bad, false), "{bad:?}");
        }
        assert!(valid_domain("*.a.uz", true));
        assert!(!valid_domain("*.*.a.uz", true));
        assert!(!valid_domain(&format!("{}.uz", "a".repeat(64)), false));
    }

    #[test]
    fn docroots() {
        for ok in ["www/a.uz", "www", "www/a.uz/public_html", "sub_dir/x-y"] {
            assert!(valid_docroot(ok), "{ok}");
        }
        for bad in [
            "",
            "/www",
            "www/../..",
            "www/./x",
            "www//x",
            "www/x/",
            "w w",
            "www/$x",
            "www/x;",
            "www/\"x",
            "www/x\n",
            "www/{x}",
            "../etc",
        ] {
            assert!(!valid_docroot(bad), "{bad:?}");
        }
    }

    /// Every value that reaches a template is refused if it could break out of it.
    #[test]
    fn injection_attempts_are_refused() {
        let cases: Vec<(&str, serde_json::Value)> = vec![
            ("name", json!("a.uz; include /etc/shadow")),
            ("name", json!("a.uz\n\tlocation / { }")),
            ("aliases", json!(["b.uz }"])),
            ("aliases", json!(["example.uz"])),
            ("docroot", json!("www/a\"; deny all; \"")),
            ("ips", json!(["192.0.2.1:80; listen 0.0.0.0"])),
            ("email", json!("a@b.uz\" |/bin/sh \"")),
            ("email", json!("a b@c.uz")),
            ("account", json!("root;")),
            ("expires", json!("7d; return 200")),
            ("static_ext", json!(["jpg)$ { } location ~ (x"])),
            ("tls", json!({"cert": "../../etc/shadow"})),
            ("tls", json!({"cert": ".hidden"})),
            (
                "backend",
                json!({"kind": "php", "version": "74|x", "handler": "lsapi"}),
            ),
            ("backend", json!({"kind": "app", "socket": 5000})),
            ("gzip_level", json!(10)),
            ("rate_limit", json!(0)),
        ];
        for (field, value) in cases {
            let mut v = serde_json::to_value(php_site_json()).unwrap();
            v[field] = value.clone();
            let ok = serde_json::from_value::<Site>(v).map(|s| s.validate().is_ok());
            assert!(!matches!(ok, Ok(true)), "{field} = {value} was accepted");
        }
    }

    #[test]
    fn tls_options_need_a_certificate() {
        let mut s = php_site();
        s.tls = None;
        assert!(s.validate().is_err());
        s.https_redirect = false;
        s.validate().unwrap();
        s.hsts = true;
        assert!(s.validate().is_err());
    }

    #[test]
    fn expires_values() {
        for ok in ["7d", "24h", "30m", "1y", "max", "2w", "6M"] {
            assert!(valid_expires(ok), "{ok}");
        }
        for bad in ["", "d", "7", "7x", "-1d", "7 d", "1234567d"] {
            assert!(!valid_expires(bad), "{bad}");
        }
    }

    fn php_site_json() -> serde_json::Value {
        json!({
            "account": "u1", "name": "example.uz", "aliases": ["www.example.uz"],
            "docroot": "www/example.uz", "ips": ["192.0.2.10"], "email": "webmaster@example.uz",
            "active": true, "backend": {"kind": "php", "version": "74", "handler": "lsapi"},
            "tls": {"cert": "example.uz_le1", "chain": true}, "https_redirect": true,
            "gzip_level": 5, "expires": "7d", "static_ext": ["jpg", "jpe?g"]
        })
    }
}
