//! Mail from the accounts' containers (docs/HOSTING-CONTAINERS.md §3): `sendmail` in the
//! container (PHP's `mail()`, cron's reports, scripts) is `anvis-sendmail`, which hands the
//! message to this gate over a socket mounted into every container. The agent takes the account
//! from the socket's peer credentials — never from the request — and passes the message to the
//! host's own sendmail (exim) as that account, so it is queued, signed, limited and logged as
//! the account's, exactly as from a host shell. Only the options PHP and ordinary scripts use
//! are let through; addresses must look like addresses.
//!
//! Protocol: the client sends one JSON line `{"args": [...]}`; the gate answers `{"go": true}`
//! when the account and the arguments are accepted (else `{"error": "..."}` and closes), then
//! the client sends the message and shuts down its side; the last answer is `{"ok": true}` or
//! `{"error": "..."}`. Nothing is sent that the gate would not read.

use crate::server::{Server, log, peer_uid};
use crate::sys::Sys;
use serde::Deserialize;
use std::collections::HashMap;
use std::io::{BufRead, BufReader, Read, Write};
use std::os::unix::net::{UnixListener, UnixStream};
use std::process::{Command, Stdio};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::{Duration, Instant};

/// The socket's directory is mounted read-only into every container.
pub const DIR: &str = "/run/anvis-mail";
/// The socket in that directory (deploy/runtime/anvis-sendmail knocks at DIR/SOCKET_NAME).
pub const SOCKET_NAME: &str = "mail.sock";
/// A message, headers and attachments, at most.
pub const MAX_MESSAGE: u64 = 30 * 1024 * 1024;
/// Messages being handed over at once for one account.
pub const MAX_AT_ONCE: usize = 5;
const MAX_LINE: u64 = 64 * 1024;
const MAX_RECIPIENTS: usize = 100;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Request {
    #[serde(default)]
    args: Vec<String>,
}

/// An address as sendmail takes it on its command line: no option, no space or control
/// character, at most 320 bytes, a local part and a domain.
fn is_address(a: &str) -> bool {
    a.len() <= 320
        && !a.starts_with('-')
        && a.bytes().all(|b| b > b' ' && b != 0x7f && b != b'\\')
        && a.rsplit_once('@')
            .is_some_and(|(l, d)| !l.is_empty() && d.contains('.') && !d.starts_with('.'))
}

/// The command line for the host's sendmail, from the one the container's sendmail was given:
/// -t, -i, -oi, -f/-r sender, -F name and recipients; anything else is refused.
pub fn filter_args(args: &[String]) -> Result<Vec<String>, String> {
    let mut out = vec!["-i".to_string()];
    let (mut recipients, mut t, mut it) = (0usize, false, args.iter());
    while let Some(a) = it.next() {
        match a.as_str() {
            "-t" => t = true,
            "-i" | "-oi" | "-odi" | "-odb" | "--" => {}
            "-f" | "-r" | "-F" => {
                let v = it.next().ok_or_else(|| format!("{a} needs a value"))?;
                push_value(&mut out, a, v)?;
            }
            _ if a.starts_with("-f") || a.starts_with("-r") || a.starts_with("-F") => {
                push_value(&mut out, &a[..2], &a[2..])?;
            }
            _ if a.starts_with('-') => return Err(format!("option {a} is not allowed")),
            _ => {
                if !is_address(a) {
                    return Err(format!("not an address: {a}"));
                }
                recipients += 1;
                if recipients > MAX_RECIPIENTS {
                    return Err(format!("at most {MAX_RECIPIENTS} recipients"));
                }
                out.push(a.clone());
            }
        }
    }
    if t {
        out.insert(1, "-t".into());
    } else if recipients == 0 {
        return Err("no recipients (and no -t)".into());
    }
    Ok(out)
}

fn push_value(out: &mut Vec<String>, flag: &str, v: &str) -> Result<(), String> {
    match flag {
        "-F" => {
            if v.len() > 200 || v.bytes().any(|b| b < b' ' || b == 0x7f) {
                return Err("-F: a plain name of at most 200 bytes".into());
            }
            out.extend(["-F".into(), v.into()]);
        }
        _ => {
            // an empty sender is the null sender (bounces): allowed as exim allows it
            if !v.is_empty() && v != "<>" && !is_address(v) {
                return Err(format!("not a sender address: {v}"));
            }
            out.extend(["-f".into(), v.into()]);
        }
    }
    Ok(())
}

fn at_once() -> &'static Mutex<HashMap<u32, usize>> {
    static S: OnceLock<Mutex<HashMap<u32, usize>>> = OnceLock::new();
    S.get_or_init(Default::default)
}

struct Slot(u32);

impl Slot {
    fn take(uid: u32) -> Option<Slot> {
        let mut m = at_once().lock().unwrap_or_else(|e| e.into_inner());
        let n = m.entry(uid).or_insert(0);
        if *n >= MAX_AT_ONCE {
            return None;
        }
        *n += 1;
        Some(Slot(uid))
    }
}

impl Drop for Slot {
    fn drop(&mut self) {
        let mut m = at_once().lock().unwrap_or_else(|e| e.into_inner());
        if let Some(n) = m.get_mut(&self.0) {
            *n -= 1;
            if *n == 0 {
                m.remove(&self.0);
            }
        }
    }
}

impl<S: Sys + Send + Sync + 'static> Server<S> {
    /// The mail socket: any local user may connect; only managed accounts send.
    pub fn serve_mail(self: Arc<Self>, listener: UnixListener) {
        for conn in listener.incoming() {
            let Ok(conn) = conn else { continue };
            let srv = Arc::clone(&self);
            std::thread::spawn(move || srv.mail_message(conn));
        }
    }

    fn mail_message(&self, conn: UnixStream) {
        let started = Instant::now();
        let Some(uid) = peer_uid(&conn) else { return };
        let _ = conn.set_read_timeout(Some(Duration::from_secs(60)));
        let mut w = match conn.try_clone() {
            Ok(w) => w,
            Err(_) => return,
        };
        let result = self.mail_send(uid, conn, &mut w);
        let (account, outcome) = match &result {
            Ok(a) => (a.clone(), Ok(())),
            Err((a, e)) => (a.clone(), Err(e.clone())),
        };
        log(&format!(
            r#""event":"mail","uid":{uid},"account":{},"ok":{},"detail":{},"ms":{}"#,
            serde_json::Value::from(account),
            outcome.is_ok(),
            serde_json::Value::from(outcome.clone().err().unwrap_or_default()),
            started.elapsed().as_millis()
        ));
        let reply = match outcome {
            Ok(()) => serde_json::json!({"ok": true}),
            Err(e) => serde_json::json!({"error": e}),
        };
        let _ = w.write_all(format!("{reply}\n").as_bytes());
    }

    /// Hands the message to the host's sendmail as the account; the account's name, or the
    /// refusal (with the name when known).
    fn mail_send(
        &self,
        uid: u32,
        conn: UnixStream,
        w: &mut UnixStream,
    ) -> Result<String, (String, String)> {
        let mut r = BufReader::new(conn);
        let mut line = String::new();
        (&mut r)
            .take(MAX_LINE)
            .read_line(&mut line)
            .map_err(|e| (String::new(), format!("request: {e}")))?;
        let req: Request = serde_json::from_str(line.trim_end())
            .map_err(|e| (String::new(), format!("request: {e}")))?;
        let name =
            crate::ssh::name_of_uid(uid).ok_or((String::new(), "not a hosting account".into()))?;
        match self.ops.must(&name) {
            Ok(u) if u.uid == uid => {}
            _ => return Err((name, "not a hosting account".into())),
        }
        let args = filter_args(&req.args).map_err(|e| (name.clone(), e))?;
        let _slot = Slot::take(uid).ok_or_else(|| {
            (
                name.clone(),
                format!("at most {MAX_AT_ONCE} messages at once"),
            )
        })?;
        let cfg = &self.ops.cfg;
        let mut child = Command::new(&cfg.web.runuser)
            .args(["-u", &name, "--", &cfg.mail.sendmail])
            .args(&args)
            .env_clear()
            .env("PATH", "/usr/sbin:/usr/bin:/sbin:/bin")
            .stdin(Stdio::piped())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| (name.clone(), format!("sendmail: {e}")))?;
        // accepted: now the message
        if let Err(e) = w.write_all(b"{\"go\":true}\n") {
            let _ = child.kill();
            let _ = child.wait();
            return Err((name, format!("client: {e}")));
        }
        let mut stdin = child
            .stdin
            .take()
            .ok_or((name.clone(), "sendmail: no stdin".into()))?;
        let copied = std::io::copy(&mut (&mut r).take(MAX_MESSAGE + 1), &mut stdin);
        drop(stdin);
        let too_big = matches!(copied, Ok(n) if n > MAX_MESSAGE);
        if too_big {
            let _ = child.kill();
        }
        let out = child
            .wait_with_output()
            .map_err(|e| (name.clone(), format!("sendmail: {e}")))?;
        if too_big {
            return Err((
                name,
                format!("the message is larger than {} MiB", MAX_MESSAGE >> 20),
            ));
        }
        copied.map_err(|e| (name.clone(), format!("message: {e}")))?;
        if !out.status.success() {
            let e = String::from_utf8_lossy(&out.stderr);
            return Err((
                name,
                format!(
                    "sendmail: {}",
                    e.trim().chars().take(500).collect::<String>()
                ),
            ));
        }
        Ok(name)
    }
}

#[cfg(test)]
mod t {
    use super::*;

    fn v(a: &[&str]) -> Vec<String> {
        a.iter().map(|s| s.to_string()).collect()
    }

    #[test]
    fn the_options_php_and_scripts_use() {
        // PHP's default sendmail_path, with mail()'s fifth argument
        assert_eq!(
            filter_args(&v(&["-t", "-i", "-fnoreply@a.uz"])).unwrap(),
            v(&["-i", "-t", "-f", "noreply@a.uz"])
        );
        assert_eq!(
            filter_args(&v(&[
                "-oi", "-f", "x@a.uz", "-F", "Shop", "b@c.uz", "d@e.uz"
            ]))
            .unwrap(),
            v(&["-i", "-f", "x@a.uz", "-F", "Shop", "b@c.uz", "d@e.uz"])
        );
        assert_eq!(
            filter_args(&v(&["-t", "-f", ""])).unwrap(),
            v(&["-i", "-t", "-f", ""])
        );
    }

    #[test]
    fn anything_else_is_refused() {
        for bad in [
            v(&["-t", "-C", "/tmp/exim.conf"]),
            v(&["-be", "${run{/bin/sh}}"]),
            v(&["-bh", "1.2.3.4"]),
            v(&["-t", "-d"]),
            v(&["-oMr", "x"]),
            v(&["not-an-address"]),
            v(&["a@b"]),
            v(&["a b@c.uz"]),
            v(&["-f", "-C"]),
            v(&["-F", "line\nbreak", "a@b.uz"]),
            v(&[]),
        ] {
            assert!(filter_args(&bad).is_err(), "{bad:?}");
        }
        let many: Vec<String> = (0..=MAX_RECIPIENTS).map(|i| format!("u{i}@a.uz")).collect();
        assert!(filter_args(&many).is_err());
    }
}
