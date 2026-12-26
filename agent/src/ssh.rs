//! SSH and SFTP sessions of accounts, run inside their containers (docs/HOSTING-CONTAINERS.md §5).
//!
//! The host's sshd authenticates the account (password or key) and, for the group `anvis-ssh`,
//! runs `anvis-agent ssh-enter` as the account (ForceCommand). That hands its stdin, stdout and
//! stderr (the session's terminal or pipes) over the gate socket to the agent with SCM_RIGHTS,
//! with the command asked for (SSH_ORIGINAL_COMMAND: sftp-server, scp, rsync, git …). The agent
//! takes the account from the socket's peer credentials — never from the request — and runs
//! the shell or the command in the account's own container, as the account, on those
//! descriptors. Nothing of the host is reachable from such a session.

use crate::proto::OpError;
use crate::server::{Server, log, peer_uid};
use crate::sys::Sys;
use serde::Deserialize;
use std::collections::HashMap;
use std::io::{Read, Write};
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd, RawFd};
use std::os::unix::net::{UnixListener, UnixStream};
use std::os::unix::process::{CommandExt, ExitStatusExt};
use std::process::{Command, Stdio};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::{Duration, Instant};

pub const SOCKET: &str = "/run/anvis/ssh.sock";
/// Sessions open at once for one account.
pub const MAX_SESSIONS: usize = 10;
const MAX_HELLO: usize = 70 * 1024;

#[derive(Deserialize, Debug, PartialEq)]
#[serde(deny_unknown_fields)]
pub struct Hello {
    #[serde(default)]
    pub tty: bool,
    #[serde(default)]
    pub command: Option<String>,
    #[serde(default)]
    pub term: Option<String>,
    /// A cron job (cron-shell), not an SSH session: its own count of sessions, and a job
    /// that ran is not logged (one a minute would bury the sign-ins).
    #[serde(default)]
    pub cron: bool,
}

/// The request line, checked: a command of at most 64 KiB without NUL, a plain TERM.
pub fn parse_hello(line: &[u8]) -> Result<Hello, String> {
    let h: Hello = serde_json::from_slice(line).map_err(|e| format!("request: {e}"))?;
    if let Some(c) = &h.command
        && (c.len() > 64 * 1024 || c.contains('\0'))
    {
        return Err("command: at most 64 KiB, no NUL".into());
    }
    if let Some(t) = &h.term
        && (t.is_empty()
            || t.len() > 64
            || !t
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"._+-".contains(&b)))
    {
        return Err("term: letters, digits . _ + -".into());
    }
    Ok(h)
}

/// The `docker exec` that runs the session in the account's container.
pub fn exec_argv(
    docker: &str,
    container: &str,
    u: &crate::sys::User,
    home: &str,
    h: &Hello,
    tty: bool,
) -> Vec<String> {
    let mut v: Vec<String> = vec![docker.into(), "exec".into(), "-i".into()];
    if tty {
        v.push("-t".into());
    }
    v.push(format!("--user={}:{}", u.uid, u.gid));
    v.push(format!("--workdir={home}"));
    for (k, val) in [
        ("HOME", home),
        ("USER", &u.name),
        ("LOGNAME", &u.name),
        ("SHELL", "/bin/bash"),
        ("TERM", h.term.as_deref().unwrap_or("xterm")),
    ] {
        v.push(format!("--env={k}={val}"));
    }
    v.push(container.into());
    match h.command.as_deref() {
        // SFTP, whatever the host's sshd calls it, is the container's sftp-server: started
        // directly, so that nothing a login profile prints can spoil its protocol
        Some(c) if is_sftp(c) => v.push(SFTP_SERVER.into()),
        Some(c) => v.extend(["/bin/bash".into(), "-l".into(), "-c".into(), c.into()]),
        None => v.extend(["/bin/bash".into(), "-l".into()]),
    }
    v
}

pub const SFTP_SERVER: &str = "/usr/libexec/openssh/sftp-server";

fn is_sftp(c: &str) -> bool {
    let c = c.trim();
    c == "internal-sftp"
        || c == "sftp-server"
        || (c.starts_with('/') && c.ends_with("/sftp-server"))
}

fn sessions() -> &'static Mutex<HashMap<(u32, bool), usize>> {
    static S: OnceLock<Mutex<HashMap<(u32, bool), usize>>> = OnceLock::new();
    S.get_or_init(Default::default)
}

/// Cron jobs of one account running at once through the gate.
pub const MAX_CRON_JOBS: usize = 20;

/// Counts a session of `uid` while it lives; refused past MAX_SESSIONS (SSH) or
/// MAX_CRON_JOBS (cron), each counted on its own.
pub struct Slot((u32, bool));

impl Slot {
    #[cfg(test)]
    pub fn take(uid: u32) -> Option<Slot> {
        Self::take_kind(uid, false)
    }

    pub fn take_kind(uid: u32, cron: bool) -> Option<Slot> {
        let mut m = sessions().lock().unwrap_or_else(|e| e.into_inner());
        let n = m.entry((uid, cron)).or_insert(0);
        if *n >= if cron { MAX_CRON_JOBS } else { MAX_SESSIONS } {
            return None;
        }
        *n += 1;
        Some(Slot((uid, cron)))
    }
}

impl Drop for Slot {
    fn drop(&mut self) {
        let mut m = sessions().lock().unwrap_or_else(|e| e.into_inner());
        if let Some(n) = m.get_mut(&self.0) {
            *n -= 1;
            if *n == 0 {
                m.remove(&self.0);
            }
        }
    }
}

/// The account name of a uid (getpwuid_r).
pub(crate) fn name_of_uid(uid: u32) -> Option<String> {
    let mut pw: libc::passwd = unsafe { std::mem::zeroed() };
    let mut buf = vec![0 as libc::c_char; 16384];
    let mut out: *mut libc::passwd = std::ptr::null_mut();
    // SAFETY: pw, buf and out are valid for the sizes given; the result points into them.
    let rc = unsafe { libc::getpwuid_r(uid, &mut pw, buf.as_mut_ptr(), buf.len(), &mut out) };
    if rc != 0 || out.is_null() || pw.pw_name.is_null() {
        return None;
    }
    // SAFETY: pw_name is a NUL-terminated string inside buf.
    let name = unsafe { std::ffi::CStr::from_ptr(pw.pw_name) };
    name.to_str().ok().map(str::to_string)
}

/// Reads one message with descriptors attached (SCM_RIGHTS), closing them on exec.
fn recv_fds(fd: RawFd, buf: &mut [u8]) -> std::io::Result<(usize, Vec<OwnedFd>)> {
    let mut iov = libc::iovec {
        iov_base: buf.as_mut_ptr().cast(),
        iov_len: buf.len(),
    };
    // SAFETY: CMSG_SPACE is a size computation.
    let space =
        unsafe { libc::CMSG_SPACE((4 * std::mem::size_of::<libc::c_int>()) as u32) } as usize;
    let mut cbuf = vec![0u64; space.div_ceil(8)];
    // SAFETY: an all-zero msghdr is a valid empty one; its pointers are set below.
    let mut msg: libc::msghdr = unsafe { std::mem::zeroed() };
    msg.msg_iov = &mut iov;
    msg.msg_iovlen = 1;
    msg.msg_control = cbuf.as_mut_ptr().cast();
    msg.msg_controllen = space as _;
    // SAFETY: msg points at iov and cbuf, alive for the call.
    let n = unsafe { libc::recvmsg(fd, &mut msg, libc::MSG_CMSG_CLOEXEC) };
    if n < 0 {
        return Err(std::io::Error::last_os_error());
    }
    let mut fds = Vec::new();
    // SAFETY: the control buffer was filled by the kernel; the CMSG_* walk stays inside it,
    // and every descriptor in an SCM_RIGHTS message is new and ours to own.
    unsafe {
        let mut c = libc::CMSG_FIRSTHDR(&msg);
        while !c.is_null() {
            if (*c).cmsg_level == libc::SOL_SOCKET && (*c).cmsg_type == libc::SCM_RIGHTS {
                let data = libc::CMSG_DATA(c) as *const libc::c_int;
                let count = ((*c).cmsg_len as usize - libc::CMSG_LEN(0) as usize)
                    / std::mem::size_of::<libc::c_int>();
                for i in 0..count {
                    fds.push(OwnedFd::from_raw_fd(std::ptr::read_unaligned(data.add(i))));
                }
            }
            c = libc::CMSG_NXTHDR(&msg, c);
        }
    }
    if msg.msg_flags & libc::MSG_CTRUNC != 0 {
        return Err(std::io::Error::other("too many descriptors"));
    }
    Ok((n as usize, fds))
}

/// Sends `data` with stdin, stdout and stderr attached.
fn send_stdio(fd: RawFd, data: &[u8]) -> std::io::Result<()> {
    let fds: [libc::c_int; 3] = [0, 1, 2];
    let mut iov = libc::iovec {
        iov_base: data.as_ptr() as *mut _,
        iov_len: data.len(),
    };
    let size = std::mem::size_of_val(&fds);
    // SAFETY: size computations.
    let space = unsafe { libc::CMSG_SPACE(size as u32) } as usize;
    let mut cbuf = vec![0u64; space.div_ceil(8)];
    // SAFETY: as in recv_fds; the header is filled in before sendmsg reads it.
    unsafe {
        let mut msg: libc::msghdr = std::mem::zeroed();
        msg.msg_iov = &mut iov;
        msg.msg_iovlen = 1;
        msg.msg_control = cbuf.as_mut_ptr().cast();
        msg.msg_controllen = space as _;
        let c = libc::CMSG_FIRSTHDR(&msg);
        (*c).cmsg_level = libc::SOL_SOCKET;
        (*c).cmsg_type = libc::SCM_RIGHTS;
        (*c).cmsg_len = libc::CMSG_LEN(size as u32) as _;
        std::ptr::copy_nonoverlapping(fds.as_ptr(), libc::CMSG_DATA(c) as *mut libc::c_int, 3);
        let n = libc::sendmsg(fd, &msg, libc::MSG_NOSIGNAL);
        if n < 0 {
            return Err(std::io::Error::last_os_error());
        }
        if (n as usize) < data.len() {
            return Err(std::io::Error::other("short send"));
        }
    }
    Ok(())
}

impl<S: Sys + Send + Sync + 'static> Server<S> {
    /// The gate socket: any local user may connect; only managed accounts get a session.
    pub fn serve_ssh(self: Arc<Self>, listener: UnixListener) {
        for conn in listener.incoming() {
            let Ok(conn) = conn else { continue };
            let srv = Arc::clone(&self);
            std::thread::spawn(move || srv.ssh_session(conn));
        }
    }

    fn ssh_session(&self, mut conn: UnixStream) {
        let started = Instant::now();
        let Some(uid) = peer_uid(&conn) else { return };
        let _ = conn.set_read_timeout(Some(Duration::from_secs(10)));
        let mut buf = vec![0u8; MAX_HELLO];
        let (mut n, fds) = match recv_fds(conn.as_raw_fd(), &mut buf) {
            Ok(r) => r,
            Err(_) => return,
        };
        // the rest of the line, if the kernel split it
        while n < buf.len() && !buf[..n].contains(&b'\n') {
            match conn.read(&mut buf[n..]) {
                Ok(0) | Err(_) => break,
                Ok(k) => n += k,
            }
        }
        let reply = |conn: &mut UnixStream, v: serde_json::Value| {
            let _ = conn.write_all(format!("{v}\n").as_bytes());
        };
        let audit = |account: &str, ok: bool, detail: &str| {
            log(&format!(
                r#""event":"ssh","uid":{uid},"account":{},"ok":{ok},"detail":{},"ms":{}"#,
                serde_json::Value::from(account),
                serde_json::Value::from(detail),
                started.elapsed().as_millis()
            ))
        };
        let refuse = |conn: &mut UnixStream, msg: &str, account: &str| {
            audit(account, false, msg);
            reply(conn, serde_json::json!({"error": msg}));
        };
        if fds.len() != 3 {
            return refuse(&mut conn, "expected stdin, stdout and stderr", "");
        }
        let line = buf[..n].split(|b| *b == b'\n').next().unwrap_or_default();
        let hello = match parse_hello(line) {
            Ok(h) => h,
            Err(e) => return refuse(&mut conn, &e, ""),
        };
        let Some(name) = name_of_uid(uid) else {
            return refuse(&mut conn, "not a hosting account", "");
        };
        let u = match self.ops.must(&name) {
            Ok(u) if u.uid == uid => u,
            _ => return refuse(&mut conn, "not a hosting account", &name),
        };
        let container = crate::container::name_of(&u.name);
        match self.ops.container_state(&container) {
            Ok(Some((_, _, true))) => {}
            _ => {
                return refuse(
                    &mut conn,
                    "the hosting is not running (suspended or being moved)",
                    &name,
                );
            }
        }
        let Some(_slot) = Slot::take_kind(uid, hello.cron) else {
            let max = if hello.cron {
                MAX_CRON_JOBS
            } else {
                MAX_SESSIONS
            };
            return refuse(&mut conn, &format!("at most {max} at once"), &name);
        };
        let [stdin, stdout, stderr]: [OwnedFd; 3] = match fds.try_into() {
            Ok(a) => a,
            Err(_) => return,
        };
        // SAFETY: isatty only reads the descriptor's type.
        let tty = hello.tty && unsafe { libc::isatty(stdin.as_raw_fd()) } == 1;
        let home = self.ops.home_of(&u.name).to_string_lossy().to_string();
        let argv = exec_argv(
            &self.ops.cfg.container.docker,
            &container,
            &u,
            &home,
            &hello,
            tty,
        );
        let _ = conn.set_read_timeout(None);
        let mut cmd = Command::new(&argv[0]);
        cmd.args(&argv[1..])
            .env_clear()
            .env("PATH", "/usr/sbin:/usr/bin:/sbin:/bin")
            .stdin(Stdio::from(stdin))
            .stdout(Stdio::from(stdout))
            .stderr(Stdio::from(stderr));
        // its own session: the terminal's signals are not docker's (with -t it reads the
        // keys raw and passes Ctrl-C on as a key)
        // SAFETY: setsid is async-signal-safe.
        unsafe {
            cmd.pre_exec(|| {
                if libc::setsid() < 0 {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }
        let mut child = match cmd.spawn() {
            Ok(c) => c,
            Err(e) => return refuse(&mut conn, &format!("docker: {e}"), &name),
        };
        // a resized window: ssh-enter says "winch", docker reads the new size from the terminal
        if tty && let Ok(rx) = conn.try_clone() {
            let pid = child.id() as libc::pid_t;
            std::thread::spawn(move || {
                use std::io::BufRead;
                for line in std::io::BufReader::new(rx).lines() {
                    match line {
                        // SAFETY: a signal to our own child, not reaped while the session's
                        // connection is open (the reply, after wait, ends it)
                        Ok(l) if l == "winch" => unsafe {
                            libc::kill(pid, libc::SIGWINCH);
                        },
                        _ => break,
                    }
                }
            });
        }
        let code = match child.wait() {
            Ok(st) => st.code().unwrap_or_else(|| 128 + st.signal().unwrap_or(0)),
            Err(e) => return refuse(&mut conn, &format!("docker: {e}"), &name),
        };
        if !hello.cron {
            audit(&name, true, if tty { "shell" } else { "command" });
        }
        reply(&mut conn, serde_json::json!({"exit": code}));
        // the window-size reader holds a copy of the connection: end it for both
        let _ = conn.shutdown(std::net::Shutdown::Both);
    }
}

static WINCH_FD: std::sync::atomic::AtomicI32 = std::sync::atomic::AtomicI32::new(-1);

extern "C" fn on_winch(_: libc::c_int) {
    let fd = WINCH_FD.load(std::sync::atomic::Ordering::Relaxed);
    if fd >= 0 {
        // SAFETY: write(2) is async-signal-safe; the buffer is static.
        unsafe {
            libc::write(fd, b"winch\n".as_ptr().cast(), 6);
        }
    }
}

/// `anvis-agent ssh-enter`: run by sshd as the account; hands the session to the agent.
pub fn enter(socket: &str) -> ! {
    let hello = serde_json::json!({
        // SAFETY: isatty only reads the descriptor's type.
        "tty": unsafe { libc::isatty(0) } == 1,
        "command": std::env::var("SSH_ORIGINAL_COMMAND").ok().filter(|c| !c.is_empty()),
        "term": std::env::var("TERM").ok().filter(|t| !t.is_empty()),
    });
    session(socket, hello)
}

/// cron-shell: cronie runs every job of an account in its container as `SHELL -c COMMAND`
/// (the agent's crontab names this as SHELL); the job runs there through the gate.
pub fn cron_shell(socket: &str, args: &[String]) -> ! {
    let cmd = match args {
        [c, cmd] if c == "-c" => cmd.clone(),
        _ => {
            eprintln!("usage: cron-shell -c COMMAND");
            std::process::exit(2)
        }
    };
    session(
        socket,
        serde_json::json!({"tty": false, "command": cmd, "cron": true}),
    )
}

fn session(socket: &str, hello: serde_json::Value) -> ! {
    let fail = |msg: &str| -> ! {
        eprintln!("anvis: {msg}");
        std::process::exit(1)
    };
    let conn = UnixStream::connect(socket)
        .unwrap_or_else(|_| fail("the hosting gateway is not available, try again shortly"));
    if let Err(e) = send_stdio(conn.as_raw_fd(), format!("{hello}\n").as_bytes()) {
        fail(&format!("gateway: {e}"));
    }
    // the session's signals belong to the session, which now runs in the container; a
    // resized window is passed on
    WINCH_FD.store(conn.as_raw_fd(), std::sync::atomic::Ordering::Relaxed);
    // SAFETY: plain dispositions, and a handler that only calls write(2).
    unsafe {
        for s in [
            libc::SIGINT,
            libc::SIGQUIT,
            libc::SIGTSTP,
            libc::SIGHUP,
            libc::SIGPIPE,
        ] {
            libc::signal(s, libc::SIG_IGN);
        }
        let mut sa: libc::sigaction = std::mem::zeroed();
        sa.sa_sigaction = on_winch as *const () as usize;
        sa.sa_flags = libc::SA_RESTART;
        libc::sigaction(libc::SIGWINCH, &sa, std::ptr::null_mut());
    }
    let mut out = String::new();
    let _ = std::io::BufRead::read_line(&mut std::io::BufReader::new(&conn), &mut out);
    let v: serde_json::Value = serde_json::from_str(out.trim()).unwrap_or_default();
    if let Some(code) = v["exit"].as_i64() {
        std::process::exit(code.clamp(0, 255) as i32);
    }
    fail(
        v["error"]
            .as_str()
            .unwrap_or("the session ended unexpectedly"),
    )
}

/// The account's membership of the SSH group (sshd lets only that group in, into the gate).
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct AccessArgs {
    pub account: String,
    pub enabled: bool,
}

pub const GROUP: &str = "anvis-ssh";

impl<S: Sys> crate::ops::Ops<S> {
    pub(crate) fn ssh_access(&self, a: AccessArgs) -> Result<serde_json::Value, OpError> {
        let u = self.must(&a.account)?;
        if !self.sys.group_exists(GROUP) {
            self.sys.run(&["/usr/sbin/groupadd", "-r", GROUP], None)?;
        }
        let flag = if a.enabled { "-a" } else { "-d" };
        match self
            .sys
            .run(&["/usr/bin/gpasswd", flag, &u.name, GROUP], None)
        {
            Ok(_) => {}
            // removing one who is not in the group is done already
            Err(e) if !a.enabled && e.message.contains("is not a member") => {}
            Err(e) => return Err(e),
        }
        Ok(serde_json::json!({"account": u.name, "ssh": a.enabled}))
    }
}
