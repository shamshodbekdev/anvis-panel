//! anvis-agent — AnvisPanel's privileged node agent.
//!
//! Runs as root on every hosting node and does the few things that need root, as a
//! closed set of typed operations (see `ops`). The control plane (`anvisd`, unprivileged)
//! talks to it over a unix socket; only the uids given with `--allow-uid` may connect.
//! There is no "run this command" operation, and no argument ever reaches a shell.

mod container;
mod cron;
mod db;
mod dns;
mod files;
mod ftp;
mod guard;
mod lve;
mod mail;
mod mailgate;
mod maps;
mod ops;
mod pg;
mod proto;
mod server;
mod ssh;
mod sys;
mod web;

use std::os::unix::fs::PermissionsExt;
use std::sync::Arc;

const USAGE: &str =
    "usage: anvis-agent [render] [--socket PATH] [--socket-gid GID] [--allow-uid UID]... \
[--node NAME] [--home-base DIR] [--web-group NAME] [--web-user NAME] [--max-in-flight N] \
[--default-ip IP] [--backend-ip IP] [--backend-port N] [--dhparam FILE] [--no-apache] [--logrotate-dir DIR | --no-logrotate] \
[--ssh-socket PATH] [--mail-dir DIR] [--sendmail PATH]

anvis-agent render reads sites (a JSON array) on stdin and prints their nginx and Apache
configuration as JSON, without root and without touching the system.";

/// The release this build belongs to (ANVIS_VERSION at build time), else the crate's version.
pub(crate) const VERSION: &str = match option_env!("ANVIS_VERSION") {
    Some(v) => v,
    None => env!("CARGO_PKG_VERSION"),
};

fn main() {
    let mut cfg = ops::Config::default();
    let mut socket = String::from("/run/anvis/agent.sock");
    let mut socket_gid: Option<u32> = None;
    let mut allowed = vec![0u32];
    let mut max_in_flight = 16usize;
    let mut web = web::WebConfig::default();

    if std::env::args().nth(1).as_deref() == Some("file-helper") {
        std::process::exit(files::helper_main());
    }
    // cronie runs a moved account's jobs as `cron-shell -c COMMAND` (a link to the agent)
    let argv: Vec<String> = std::env::args().collect();
    if argv
        .first()
        .is_some_and(|a| a.rsplit('/').next() == Some("cron-shell"))
    {
        ssh::cron_shell(ssh::SOCKET, &argv[1..]);
    }
    if std::env::args().nth(1).as_deref() == Some("ssh-enter") {
        let socket = std::env::args()
            .nth(2)
            .unwrap_or_else(|| ssh::SOCKET.into());
        ssh::enter(&socket);
    }
    let mut ssh_socket: Option<String> = None;
    let mut mail_dir: Option<String> = None;
    let mut it = std::env::args().skip(1).peekable();
    let render = it.next_if(|a| a == "render").is_some();
    while let Some(flag) = it.next() {
        let mut val = || {
            it.next()
                .unwrap_or_else(|| die(&format!("{flag} needs a value")))
        };
        match flag.as_str() {
            "--socket" => socket = val(),
            "--socket-gid" => socket_gid = Some(num(&val())),
            "--allow-uid" => allowed.push(num(&val())),
            "--node" => cfg.node = val(),
            "--home-base" => {
                cfg.home_base = val().into();
                web.home_base = cfg.home_base.display().to_string();
            }
            "--default-ip" => web.default_ip = ip(&val()),
            "--backend-ip" => web.backend_ip = ip(&val()),
            "--backend-port" => web.backend_port = num(&val()) as u16,
            "--dhparam" => web.dhparam = Some(val()),
            "--no-apache" => web.apache = None,
            "--web-group" => cfg.web_group = val(),
            "--web-user" => cfg.web_user = val(),
            "--dns-database" => cfg.dns.database = val(),
            "--runtime-image" => cfg.container.image = val(),
            "--hosting-network" => cfg.container.network = val(),
            "--hosting-bridge" => cfg.container.bridge = val(),
            "--panel-tls" => cfg.web.panel_tls = val(),
            "--traffic-log" => cfg.web.traffic_log = val(),
            "--logrotate-dir" => web.logrotate_dir = Some(val()),
            "--no-logrotate" => web.logrotate_dir = None,
            "--io-device" => cfg.container.io_device = val(),
            "--docker" => cfg.container.docker = val(),
            "--ssh-socket" => ssh_socket = Some(val()),
            "--mail-dir" => mail_dir = Some(val()),
            "--sendmail" => cfg.mail.sendmail = val(),
            "--account-state" => cfg.container.state_dir = val(),
            "--max-in-flight" => max_in_flight = num(&val()) as usize,
            "--version" => {
                println!("anvis-agent {}", crate::VERSION);
                return;
            }
            _ => die(USAGE),
        }
    }
    cfg.web = web;
    if let Some(dir) = &mail_dir {
        // the gate's directory is mounted into every container (its sendmail knocks there)
        cfg.container.mail_dir = dir.clone();
    }
    if render {
        render_stdin(&cfg.web);
        return;
    }
    // SAFETY: geteuid has no preconditions.
    if unsafe { libc::geteuid() } != 0 {
        die("anvis-agent must run as root");
    }

    // the cron shell named in moved accounts' crontabs: a link to this program
    if let Err(e) = cron::ensure_shell_link(&cfg.cron.shell) {
        server::log(&format!(
            r#""event":"warn","detail":{}"#,
            serde_json::Value::from(e)
        ));
    }

    let _ = std::fs::remove_file(&socket);
    let listener = std::os::unix::net::UnixListener::bind(&socket)
        .unwrap_or_else(|e| die(&format!("bind {socket}: {e}")));
    // the socket is reachable by root and the control plane's group; the peer check is the gate
    let _ = std::fs::set_permissions(&socket, std::fs::Permissions::from_mode(0o660));
    if let Some(gid) = socket_gid {
        let _ = std::os::unix::fs::chown(&socket, Some(0), Some(gid));
    }

    server::log(&format!(
        r#""event":"start","node":"{}","socket":"{}""#,
        cfg.node, socket
    ));
    let srv = Arc::new(server::Server::new(
        ops::Ops {
            cfg,
            sys: sys::RealSys::default(),
            web_state: Default::default(),
        },
        allowed,
        max_in_flight,
    ));
    if let Some(path) = ssh_socket {
        let _ = std::fs::remove_file(&path);
        let l = std::os::unix::net::UnixListener::bind(&path)
            .unwrap_or_else(|e| die(&format!("bind {path}: {e}")));
        // every local user may knock; the peer's uid decides (only managed accounts get in)
        let _ = std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o666));
        let s = Arc::clone(&srv);
        std::thread::spawn(move || s.serve_ssh(l));
    }
    if let Some(dir) = mail_dir {
        let _ = std::fs::create_dir_all(&dir);
        let _ = std::fs::set_permissions(&dir, std::fs::Permissions::from_mode(0o755));
        let path = format!("{dir}/{}", mailgate::SOCKET_NAME);
        let _ = std::fs::remove_file(&path);
        let l = std::os::unix::net::UnixListener::bind(&path)
            .unwrap_or_else(|e| die(&format!("bind {path}: {e}")));
        // every local user may knock; the peer's uid decides (only managed accounts send)
        let _ = std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o666));
        let s = Arc::clone(&srv);
        std::thread::spawn(move || s.serve_mail(l));
    }
    srv.serve(listener);
}

/// `render`: sites in, configuration out; every site is validated first.
fn render_stdin(web: &web::WebConfig) {
    let mut input = String::new();
    std::io::Read::read_to_string(&mut std::io::stdin(), &mut input)
        .unwrap_or_else(|e| die(&format!("stdin: {e}")));
    let sites: Vec<web::Site> =
        serde_json::from_str(&input).unwrap_or_else(|e| die(&format!("sites: {e}")));
    let mut out = Vec::new();
    for site in &sites {
        if let Err(e) = site.validate() {
            die(&format!("{}: {}", site.name, e.message));
        }
        out.push(serde_json::json!({
            "name": site.name,
            "nginx": {"path": web::nginx::path(web, site), "text": web::nginx::render(web, site)},
            "apache": web::apache::render(web, site)
                .map(|t| serde_json::json!({"path": web::apache::path(web, site), "text": t})),
        }));
    }
    println!("{}", serde_json::Value::Array(out));
}

fn ip(s: &str) -> String {
    match s.parse::<std::net::IpAddr>() {
        Ok(a) => a.to_string(),
        Err(_) => die(&format!("not an IP address: {s}")),
    }
}

fn num(s: &str) -> u32 {
    s.parse()
        .unwrap_or_else(|_| die(&format!("not a number: {s}")))
}

fn die(msg: &str) -> ! {
    eprintln!("anvis-agent: {msg}");
    std::process::exit(2)
}

#[cfg(test)]
mod tests;
