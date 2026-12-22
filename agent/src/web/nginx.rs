//! nginx server blocks of a site, in the layout hosting nodes already use:
//! <nginx_vhosts>/<account>/<site>.conf, logs in <log_dir>, per-site and per-account
//! include directories, PHP and applications behind a fallback location.

use super::{Backend, RATE_TIERS, Site, WebConfig, WwwRedirect};
use std::fmt::Write;

const GZIP_TYPES: &str = "text/plain text/css application/json application/x-javascript \
text/xml application/xml application/xml+rss text/javascript application/javascript image/svg+xml";
const TLS_CIPHERS: &str = "EECDH:+AES256:-3DES:RSA+AES:!NULL:!RC4";
const HSTS: &str = "\"max-age=63072000; includeSubDomains; preload\"";

/// Indented configuration text.
struct Out {
    s: String,
    depth: usize,
}

impl Out {
    fn line(&mut self, text: &str) {
        for _ in 0..self.depth {
            self.s.push('\t');
        }
        self.s.push_str(text);
        self.s.push('\n');
    }
    fn open(&mut self, head: &str) {
        self.line(&format!("{head} {{"));
        self.depth += 1;
    }
    fn close(&mut self) {
        self.depth -= 1;
        self.line("}");
    }
}

/// Path of the site's configuration file.
pub fn path(cfg: &WebConfig, site: &Site) -> String {
    format!("{}/{}/{}.conf", cfg.nginx_vhosts, site.account, site.name)
}

/// The configuration file of a site. The site must have passed validate().
pub fn render(cfg: &WebConfig, site: &Site) -> String {
    let mut o = Out {
        s: String::new(),
        depth: 0,
    };
    server(&mut o, cfg, site, false);
    if site.tls.is_some() {
        server(&mut o, cfg, site, true);
    }
    o.s
}

/// The node-wide limit_req zones the per-site rate limits refer to (http context).
pub fn limit_zones() -> String {
    let mut s = String::from("# Written by anvis-agent: request rate zones for per-site limits.\n");
    for r in RATE_TIERS {
        let _ = writeln!(
            s,
            "limit_req_zone $binary_remote_addr zone=anvis_r{r}:10m rate={r}r/s;"
        );
    }
    s
}

fn listen(cfg: &WebConfig, site: &Site, tls: bool) -> Vec<String> {
    let port = if tls { cfg.https_port } else { 80 };
    let suffix = if tls { " ssl" } else { "" };
    let ips: Vec<&str> = if site.ips.is_empty() {
        vec![cfg.default_ip.as_str()]
    } else {
        site.ips.iter().map(String::as_str).collect()
    };
    ips.iter()
        .map(|ip| {
            if ip.contains(':') {
                format!("listen [{ip}]:{port}{suffix};")
            } else {
                format!("listen {ip}:{port}{suffix};")
            }
        })
        .collect()
}

fn server(o: &mut Out, cfg: &WebConfig, site: &Site, tls: bool) {
    let name = &site.name;
    o.open("server");
    o.line(&format!("server_name {} ;", site.names().join(" ")));
    for l in listen(cfg, site, tls) {
        o.line(&l);
    }
    if tls && let Some(t) = &site.tls {
        let dir = format!("{}/{}", cfg.cert_dir, site.account);
        let crt = if t.chain { "crtca" } else { "crt" };
        o.line(&format!("ssl_certificate \"{dir}/{}.{crt}\";", t.cert));
        o.line(&format!("ssl_certificate_key \"{dir}/{}.key\";", t.cert));
        o.line(&format!("ssl_ciphers {TLS_CIPHERS};"));
        o.line("ssl_prefer_server_ciphers on;");
        o.line("ssl_protocols TLSv1.2 TLSv1.3;");
        if let Some(dh) = &cfg.dhparam {
            o.line(&format!("ssl_dhparam {dh};"));
        }
        if site.hsts {
            o.line(&format!("add_header Strict-Transport-Security {HSTS};"));
        }
    }
    o.line("charset off;");
    o.line("disable_symlinks if_not_owner from=$root_path;");
    o.line(&format!(
        "include {}/vhosts-includes/*.conf;",
        cfg.nginx_etc
    ));
    o.line(&format!(
        "include {}/vhosts-resources/{name}/*.conf;",
        cfg.nginx_etc
    ));
    o.line(&format!(
        "include {}/users-resources/{}/*.conf;",
        cfg.nginx_etc, site.account
    ));
    o.line(&format!("access_log {}/{name}.access.log;", cfg.log_dir));
    o.line(&format!(
        "error_log {}/{name}.error.log notice;",
        cfg.log_dir
    ));
    o.line(&format!(
        "set $root_path {}/{}/data/{};",
        cfg.home_base, site.account, site.docroot
    ));
    o.line("root $root_path;");

    if !tls && site.https_redirect {
        o.line(&format!(
            "return 301 https://$host:{}$request_uri;",
            cfg.https_port
        ));
    }
    let scheme = if tls { "https" } else { "http" };
    // a disabled site answers every name with the disabled page (the previous panel drops
    // the www redirect then, and keeps the one to HTTPS)
    let www = if site.active {
        &site.www_redirect
    } else {
        &WwwRedirect::None
    };
    match www {
        WwwRedirect::None => {}
        WwwRedirect::FromWww if tls || !site.https_redirect => {
            o.open(&format!("if ($host = www.{name})"));
            o.line(&format!("return 301 {scheme}://{name}$request_uri;"));
            o.close();
        }
        WwwRedirect::ToWww if tls || !site.https_redirect => {
            o.open(&format!("if ($host = {name})"));
            o.line(&format!("return 301 {scheme}://www.{name}$request_uri;"));
            o.close();
        }
        _ => {}
    }

    if !site.active {
        o.open("location /");
        o.line("error_page 403 /disabled/index.html;");
        o.line("deny all;");
        o.close();
        o.close();
        return;
    }

    if let Some(level) = site.gzip_level {
        o.line("gzip on;");
        o.line(&format!("gzip_comp_level {level};"));
        o.line("gzip_disable \"msie6\";");
        o.line(&format!("gzip_types {GZIP_TYPES};"));
    }

    let upstream = match &site.backend {
        Backend::Static => None,
        Backend::Php { .. } => Some(format!("http://{}:{}", cfg.backend_ip, cfg.backend_port)),
        Backend::App { socket } => Some(format!(
            "http://unix:{}/{}/data/python/{socket}.sock",
            cfg.home_base, site.account
        )),
        Backend::ContainerApp { app } => Some(format!(
            "http://unix:{}/{}/data/.anvis/run/{app}.sock",
            cfg.home_base, site.account
        )),
    };
    let Some(upstream) = upstream else {
        // only files
        o.open("location /");
        static_files(o, site, "=404");
        o.line("try_files $uri $uri/ =404;");
        o.close();
        o.close();
        return;
    };

    o.open("location /");
    if matches!(site.backend, Backend::Php { .. }) {
        o.open("location ~ [^/]\\.ph(p\\d*|tml)$");
        o.line("try_files /does_not_exists @fallback;");
        o.close();
    }
    static_files(o, site, "@fallback");
    o.open("location /");
    o.line("try_files /does_not_exists @fallback;");
    o.close();
    o.close();

    o.open("location @fallback");
    o.line(&format!(
        "include {}/vhosts-resources/{name}/dynamic/*.conf;",
        cfg.nginx_etc
    ));
    if let Some(r) = site.rate_limit {
        o.line(&format!("limit_req zone=anvis_r{r} burst={};", r * 4));
        o.line("limit_req_status 429;");
    }
    o.line(&format!("proxy_pass {upstream};"));
    o.line(&format!("proxy_redirect {upstream} /;"));
    o.line("proxy_set_header Host $host;");
    o.line("proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;");
    o.line("proxy_set_header X-Forwarded-Proto $scheme;");
    o.line("proxy_set_header X-Forwarded-Port $server_port;");
    o.close();
    o.close();
}

/// The location that serves static files directly, with their cache time.
fn static_files(o: &mut Out, site: &Site, fallback: &str) {
    if site.static_ext.is_empty() {
        return;
    }
    o.open(&format!(
        "location ~* ^.+\\.({})$",
        site.static_ext.join("|")
    ));
    o.line(&format!("try_files $uri $uri/ {fallback};"));
    if let Some(e) = &site.expires {
        o.line(&format!("expires {e};"));
    }
    o.close();
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::web::tests::php_site;
    use crate::web::{PhpHandler, Tls};

    fn cfg() -> WebConfig {
        WebConfig {
            dhparam: Some("/etc/ssl/certs/dhparam4096.pem".into()),
            ..WebConfig::default()
        }
    }

    fn blocks(s: &str) -> Vec<&str> {
        s.split("server {").skip(1).collect()
    }

    #[test]
    fn php_site_with_tls() {
        let out = render(&cfg(), &php_site());
        let b = blocks(&out);
        assert_eq!(b.len(), 2);
        let (plain, tls) = (b[0], b[1]);
        assert!(plain.contains("\tserver_name example.uz www.example.uz ;\n"));
        assert!(plain.contains("\tlisten 192.0.2.10:80;\n"));
        assert!(plain.contains("\treturn 301 https://$host:443$request_uri;\n"));
        assert!(!plain.contains("ssl_certificate"));
        assert!(tls.contains("\tlisten 192.0.2.10:443 ssl;\n"));
        assert!(tls.contains("ssl_certificate \"/var/www/httpd-cert/u1/example.uz_le1.crtca\";"));
        assert!(tls.contains("ssl_certificate_key \"/var/www/httpd-cert/u1/example.uz_le1.key\";"));
        assert!(tls.contains("ssl_dhparam /etc/ssl/certs/dhparam4096.pem;"));
        assert!(!tls.contains("return 301"));
        for b in [plain, tls] {
            assert!(b.contains("set $root_path /var/www/u1/data/www/example.uz;"));
            assert!(b.contains("access_log /var/www/httpd-logs/example.uz.access.log;"));
            assert!(b.contains("location ~ [^/]\\.ph(p\\d*|tml)$ {"));
            assert!(b.contains("location ~* ^.+\\.(jpg|jpeg|gif|png|svg|js|css|mp3|ogg|mpe?g|avi|zip|gz|bz2?|rar|swf|webp|woff|woff2)$ {"));
            assert!(b.contains("\t\t\texpires 7d;\n"));
            assert!(b.contains("proxy_pass http://127.0.0.1:8080;"));
            assert!(b.contains("gzip_comp_level 5;"));
            assert!(!b.contains("Strict-Transport-Security"));
        }
        assert_eq!(out.matches('{').count(), out.matches('}').count());
    }

    #[test]
    fn disabled_site_shows_the_disabled_page_only() {
        let mut s = php_site();
        s.active = false;
        let out = render(&cfg(), &s);
        for b in blocks(&out) {
            assert!(b.contains(
                "\tlocation / {\n\t\terror_page 403 /disabled/index.html;\n\t\tdeny all;\n\t}\n"
            ));
            assert!(!b.contains("proxy_pass") && !b.contains("gzip") && !b.contains("@fallback"));
        }
        // still served over TLS, still redirected
        assert!(out.contains("ssl_certificate ") && out.contains("return 301 https://"));
        // but not between www and the bare name
        for w in [WwwRedirect::FromWww, WwwRedirect::ToWww] {
            s.www_redirect = w;
            assert!(!render(&cfg(), &s).contains("if ($host = "));
        }
    }

    #[test]
    fn plain_http_site() {
        let mut s = php_site();
        s.tls = None;
        s.https_redirect = false;
        s.aliases.clear();
        s.ips.clear();
        s.gzip_level = None;
        s.expires = None;
        let out = render(&cfg(), &s);
        assert_eq!(blocks(&out).len(), 1);
        assert!(out.contains("\tserver_name example.uz ;\n\tlisten 0.0.0.0:80;\n"));
        assert!(!out.contains("return 301") && !out.contains("gzip") && !out.contains("expires"));
    }

    #[test]
    fn hsts_and_www_redirects() {
        let mut s = php_site();
        s.hsts = true;
        s.www_redirect = WwwRedirect::FromWww;
        let out = render(&cfg(), &s);
        let b = blocks(&out);
        assert!(
            !b[0].contains("Strict-Transport")
                && b[1].contains("add_header Strict-Transport-Security")
        );
        // the plain server already sends everything to https; the TLS one drops the www
        assert!(!b[0].contains("if ($host"));
        assert!(b[1].contains(
            "\tif ($host = www.example.uz) {\n\t\treturn 301 https://example.uz$request_uri;\n\t}\n"
        ));

        s.www_redirect = WwwRedirect::ToWww;
        s.https_redirect = false;
        let out = render(&cfg(), &s);
        let b = blocks(&out);
        assert!(b[0].contains(
            "if ($host = example.uz) {\n\t\treturn 301 http://www.example.uz$request_uri;"
        ));
        assert!(b[1].contains("return 301 https://www.example.uz$request_uri;"));
    }

    #[test]
    fn a_site_of_an_app_in_the_container() {
        let mut s = php_site();
        s.backend = Backend::ContainerApp { app: "api".into() };
        let out = render(&cfg(), &s);
        assert!(
            out.contains("proxy_pass http://unix:/var/www/u1/data/.anvis/run/api.sock;"),
            "{out}"
        );
        assert!(!out.contains(".ph(p"));
        s.backend = Backend::ContainerApp { app: "../x".into() };
        assert!(s.validate().is_err());
    }

    #[test]
    fn application_site_proxies_to_its_socket() {
        let mut s = php_site();
        s.backend = Backend::App { socket: 0 };
        s.expires = Some("24h".into());
        let out = render(&cfg(), &s);
        assert!(out.contains("proxy_pass http://unix:/var/www/u1/data/python/0.sock;"));
        assert!(out.contains("proxy_redirect http://unix:/var/www/u1/data/python/0.sock /;"));
        assert!(!out.contains(".ph(p"));
        assert!(out.contains("expires 24h;"));
    }

    #[test]
    fn static_site_needs_no_backend() {
        let mut s = php_site();
        s.backend = Backend::Static;
        let out = render(&cfg(), &s);
        assert!(!out.contains("proxy_pass") && !out.contains("@fallback"));
        assert!(out.contains("try_files $uri $uri/ =404;"));
    }

    #[test]
    fn ipv6_rate_limit_and_plain_certificate() {
        let mut s = php_site();
        s.ips = vec!["192.0.2.10".into(), "2001:db8::10".into()];
        s.rate_limit = Some(25);
        s.tls = Some(Tls {
            cert: "selfsigned".into(),
            chain: false,
        });
        s.backend = Backend::Php {
            version: "84".into(),
            handler: PhpHandler::Fpm,
        };
        s.validate().unwrap();
        let out = render(&WebConfig::default(), &s);
        assert!(out.contains("\tlisten 192.0.2.10:80;\n\tlisten [2001:db8::10]:80;\n"));
        assert!(out.contains("listen [2001:db8::10]:443 ssl;"));
        assert!(out.contains("limit_req zone=anvis_r25 burst=100;"));
        assert!(out.contains("/selfsigned.crt\";") && !out.contains("ssl_dhparam"));
        assert!(limit_zones().contains("zone=anvis_r25:10m rate=25r/s;"));
    }

    #[test]
    fn path_is_per_account() {
        assert_eq!(
            path(&cfg(), &php_site()),
            "/etc/nginx/vhosts/u1/example.uz.conf"
        );
    }
}
