//! anvis-agent — AnvisPanel's privileged node agent.
//!
//! Runs as root on every hosting node and does the few things that need root, as a
//! closed set of typed operations (see `ops`). The control plane (`anvisd`, unprivileged)
//! talks to it over a unix socket; only the uids given with `--allow-uid` may connect.
//! There is no "run this command" operation, and no argument ever reaches a shell.

mod ops;
mod proto;
mod server;
mod sys;
#[allow(dead_code)] // the web ops that use it follow
mod web;

use std::os::unix::fs::PermissionsExt;
use std::sync::Arc;

const USAGE: &str = "usage: anvis-agent [--socket PATH] [--socket-gid GID] [--allow-uid UID]... \
[--node NAME] [--home-base DIR] [--web-group NAME] [--web-user NAME] [--max-in-flight N]";

fn main() {
    let mut cfg = ops::Config::default();
    let mut socket = String::from("/run/anvis/agent.sock");
    let mut socket_gid: Option<u32> = None;
    let mut allowed = vec![0u32];
    let mut max_in_flight = 16usize;

    let mut it = std::env::args().skip(1);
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
            "--home-base" => cfg.home_base = val().into(),
            "--web-group" => cfg.web_group = val(),
            "--web-user" => cfg.web_user = val(),
            "--max-in-flight" => max_in_flight = num(&val()) as usize,
            "--version" => {
                println!("anvis-agent {}", env!("CARGO_PKG_VERSION"));
                return;
            }
            _ => die(USAGE),
        }
    }
    // SAFETY: geteuid has no preconditions.
    if unsafe { libc::geteuid() } != 0 {
        die("anvis-agent must run as root");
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
        },
        allowed,
        max_in_flight,
    ));
    srv.serve(listener);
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
