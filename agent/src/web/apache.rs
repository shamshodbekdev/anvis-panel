//! Apache virtual hosts behind nginx, for sites whose PHP runs in Apache:
//! <apache_vhosts>/<account>/<site>.conf. Sites without PHP have no Apache file.

use super::{Backend, PhpHandler, Site, WebConfig};

/// Path of the site's virtual host file.
pub fn path(cfg: &WebConfig, site: &Site) -> String {
    format!("{}/{}/{}.conf", cfg.apache_vhosts, site.account, site.name)
}

/// Whether the site needs an Apache virtual host at all.
pub fn needed(site: &Site) -> bool {
    matches!(site.backend, Backend::Php { .. })
}

/// The virtual host of a PHP site (None for other sites). The site must be valid.
pub fn render(cfg: &WebConfig, site: &Site) -> Option<String> {
    let Backend::Php { version, handler } = &site.backend else {
        return None;
    };
    let acc = &site.account;
    let name = &site.name;
    let data = format!("{}/{acc}/data", cfg.home_base);
    let docroot = format!("{data}/{}", site.docroot);
    let mut v = Vec::<String>::new();
    let mut l = |s: String| v.push(s);

    l(format!(
        "<VirtualHost {}:{}>",
        cfg.backend_ip, cfg.backend_port
    ));
    l(format!("\tServerName {name}"));
    if !site.aliases.is_empty() {
        l(format!("\tServerAlias {}", site.aliases.join(" ")));
    }
    l(format!("\tDocumentRoot {docroot}"));
    l(format!("\tServerAdmin {}", site.email));
    l("\tAddDefaultCharset off".into());
    l(format!("\tSuexecUserGroup {acc} {acc}"));
    l(format!(
        "\tCustomLog {}/{name}.access.log combined",
        cfg.log_dir
    ));
    l(format!("\tErrorLog {}/{name}.error.log", cfg.log_dir));

    if site.active {
        l(format!(
            "\tIncludeOptional {}/users-resources/{acc}/*.conf",
            cfg.apache_etc
        ));
        l(format!(
            "\tIncludeOptional {}/vhosts-resources/{name}/*.conf",
            cfg.apache_etc
        ));
        l("\t<FilesMatch \"\\.ph(p[3-5]?|tml)$\">".into());
        match handler {
            PhpHandler::Lsapi => {
                let h = if version == "native" {
                    "application/x-httpd-lsphp".to_string()
                } else {
                    format!("application/x-lsphp{version}")
                };
                l(format!("\t\tSetHandler {h}"));
            }
            PhpHandler::Fpm => l(format!(
                "\t\tSetHandler \"proxy:unix:{}/{acc}.sock|fcgi://localhost\"",
                cfg.fpm_socket_dir
            )),
            PhpHandler::Container => {
                let v = if version == "native" {
                    super::CONTAINER_NATIVE_PHP
                } else {
                    version.as_str()
                };
                l(format!(
                    "\t\tSetHandler \"proxy:unix:{data}/.anvis/run/php{v}.sock|fcgi://localhost\""
                ));
            }
        }
        l("\t</FilesMatch>".into());
        if *handler == PhpHandler::Lsapi {
            let values = [
                format!(
                    "sendmail_path \"/usr/sbin/sendmail -t -i -f {}\"",
                    site.email
                ),
                format!("upload_tmp_dir \"{data}/mod-tmp\""),
                format!("session.save_path \"{data}/mod-tmp\""),
                format!("open_basedir \"{data}:.\""),
            ];
            for module in ["lsapi_module", "lsphp_module"] {
                l(format!("\t<IfModule {module}>"));
                if module == "lsphp_module" {
                    l(format!("\t\tlsphp_user_group {acc} {acc}"));
                }
                for val in &values {
                    l(format!("\t\tphp_admin_value {val}"));
                }
                l("\t</IfModule>".into());
            }
        }
        l("\tSetEnvIf X-Forwarded-Proto https HTTPS=on".into());
        l("\t<FilesMatch \"\\.phps$\">".into());
        l("\t\tSetHandler application/x-httpd-php-source".into());
        l("\t</FilesMatch>".into());
    }
    l("</VirtualHost>".into());

    l(format!("<Directory {docroot}>"));
    if site.active {
        l("\tOptions -ExecCGI".into());
        if *handler == PhpHandler::Lsapi {
            for module in ["lsapi_module", "lsphp_module"] {
                l(format!("\t<IfModule {module}>"));
                l("\t\tphp_admin_flag engine on".into());
                l("\t</IfModule>".into());
            }
        }
    } else {
        l("\tErrorDocument 403 /disabled/index.html".into());
        l("\tAllowOverride none".into());
        l("\tRequire all denied".into());
    }
    l("</Directory>".into());
    let mut out = v.join("\n");
    out.push('\n');
    Some(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::web::tests::php_site;

    #[test]
    fn lsapi_site() {
        let out = render(&WebConfig::default(), &php_site()).unwrap();
        for want in [
            "<VirtualHost 127.0.0.1:8080>\n\tServerName example.uz\n\tServerAlias www.example.uz\n",
            "\tDocumentRoot /var/www/u1/data/www/example.uz\n",
            "\tServerAdmin webmaster@example.uz\n",
            "\tSuexecUserGroup u1 u1\n",
            "\tCustomLog /var/www/httpd-logs/example.uz.access.log combined\n",
            "\t\tSetHandler application/x-lsphp74\n",
            "\t\tlsphp_user_group u1 u1\n",
            "\t\tphp_admin_value open_basedir \"/var/www/u1/data:.\"\n",
            "\t\tphp_admin_value sendmail_path \"/usr/sbin/sendmail -t -i -f webmaster@example.uz\"\n",
            "\tSetEnvIf X-Forwarded-Proto https HTTPS=on\n",
            "<Directory /var/www/u1/data/www/example.uz>\n\tOptions -ExecCGI\n",
        ] {
            assert!(out.contains(want), "missing {want:?} in\n{out}");
        }
        assert_eq!(out.matches("php_admin_flag engine on").count(), 2);
        assert_eq!(
            out.matches("<IfModule").count(),
            out.matches("</IfModule>").count()
        );
    }

    #[test]
    fn disabled_site() {
        let mut s = php_site();
        s.active = false;
        let out = render(&WebConfig::default(), &s).unwrap();
        assert!(out.ends_with(
            "<Directory /var/www/u1/data/www/example.uz>\n\tErrorDocument 403 /disabled/index.html\n\tAllowOverride none\n\tRequire all denied\n</Directory>\n"
        ));
        assert!(!out.contains("SetHandler") && !out.contains("Include"));
    }

    #[test]
    fn php_in_the_accounts_container() {
        let mut s = php_site();
        s.backend = Backend::Php {
            version: "74".into(),
            handler: PhpHandler::Container,
        };
        let out = render(&WebConfig::default(), &s).unwrap();
        assert!(
            out.contains(
                "SetHandler \"proxy:unix:/var/www/u1/data/.anvis/run/php74.sock|fcgi://localhost\""
            ),
            "{out}"
        );
        assert!(!out.contains("lsphp") && !out.contains("IfModule lsapi"));
        s.backend = Backend::Php {
            version: "native".into(),
            handler: PhpHandler::Container,
        };
        assert!(
            render(&WebConfig::default(), &s)
                .unwrap()
                .contains("/var/www/u1/data/.anvis/run/php83.sock|")
        );
    }

    #[test]
    fn fpm_and_native() {
        let mut s = php_site();
        s.backend = Backend::Php {
            version: "84".into(),
            handler: PhpHandler::Fpm,
        };
        s.aliases.clear();
        let out = render(&WebConfig::default(), &s).unwrap();
        assert!(out.contains("SetHandler \"proxy:unix:/run/php-fpm/u1.sock|fcgi://localhost\""));
        assert!(!out.contains("IfModule") && !out.contains("ServerAlias"));
        s.backend = Backend::Php {
            version: "native".into(),
            handler: PhpHandler::Lsapi,
        };
        assert!(
            render(&WebConfig::default(), &s)
                .unwrap()
                .contains("SetHandler application/x-httpd-lsphp\n")
        );
    }

    #[test]
    fn only_php_sites_have_a_virtual_host() {
        let mut s = php_site();
        assert!(needed(&s));
        s.backend = Backend::App { socket: 0 };
        assert!(!needed(&s) && render(&WebConfig::default(), &s).is_none());
        s.backend = Backend::Static;
        assert!(!needed(&s));
        assert_eq!(
            path(&WebConfig::default(), &php_site()),
            "/etc/httpd/conf/vhosts/u1/example.uz.conf"
        );
    }
}
