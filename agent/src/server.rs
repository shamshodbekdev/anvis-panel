//! The unix-socket server: who may connect, how much may run at once, and an audit line
//! for every operation (never its arguments: they can hold passwords).

use crate::ops::Ops;
use crate::proto::{Code, MAX_REQUEST, OpError, Request, Response};
use crate::sys::Sys;
use std::io::{BufRead, BufReader, Read, Write};
use std::os::unix::net::{UnixListener, UnixStream};
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

pub struct Server<S: Sys> {
    pub ops: Ops<S>,
    /// Peer uids allowed to connect (root and the control plane's user).
    pub allowed_uids: Vec<u32>,
    /// Operations running at once; more are answered "busy".
    pub max_in_flight: usize,
    in_flight: AtomicUsize,
}

impl<S: Sys + 'static> Server<S> {
    pub fn new(ops: Ops<S>, allowed_uids: Vec<u32>, max_in_flight: usize) -> Self {
        Server {
            ops,
            allowed_uids,
            max_in_flight,
            in_flight: AtomicUsize::new(0),
        }
    }

    pub fn serve(self: Arc<Self>, listener: UnixListener) {
        for conn in listener.incoming() {
            let Ok(conn) = conn else { continue };
            let srv = Arc::clone(&self);
            std::thread::spawn(move || srv.connection(conn));
        }
    }

    fn connection(&self, conn: UnixStream) {
        let uid = match peer_uid(&conn) {
            Some(u) if self.allowed_uids.contains(&u) => u,
            other => {
                log(&format!(
                    r#""event":"refused_peer","uid":{}"#,
                    other.map_or(-1, i64::from)
                ));
                return;
            }
        };
        let _ = conn.set_read_timeout(Some(Duration::from_secs(300)));
        let Ok(mut writer) = conn.try_clone() else {
            return;
        };
        let mut reader = BufReader::new(conn.take(u64::MAX));
        let mut line = Vec::new();
        loop {
            line.clear();
            // bounded read: a request longer than MAX_REQUEST closes the connection
            match (&mut reader)
                .take(MAX_REQUEST as u64 + 1)
                .read_until(b'\n', &mut line)
            {
                Ok(0) | Err(_) => return,
                Ok(n) if n > MAX_REQUEST => return,
                Ok(_) => {}
            }
            let resp = self.handle(&line, uid);
            let mut out = serde_json::to_vec(&resp).unwrap_or_default();
            out.push(b'\n');
            if writer.write_all(&out).is_err() {
                return;
            }
        }
    }

    /// One request line → one response.
    pub fn handle(&self, line: &[u8], uid: u32) -> Response {
        let req: Request = match serde_json::from_slice(line) {
            Ok(r) => r,
            Err(e) => {
                return fail(
                    String::new(),
                    OpError::new(Code::Invalid, format!("request: {e}")),
                );
            }
        };
        if !req.node.is_empty() && req.node != self.ops.cfg.node {
            return fail(
                req.id,
                OpError::new(
                    Code::Unsupported,
                    format!("this is node {}", self.ops.cfg.node),
                ),
            );
        }
        if self.in_flight.fetch_add(1, Ordering::SeqCst) >= self.max_in_flight {
            self.in_flight.fetch_sub(1, Ordering::SeqCst);
            return fail(
                req.id,
                OpError::new(Code::Busy, "too many operations in flight"),
            );
        }
        let start = Instant::now();
        let result = self.ops.dispatch(&req.op, req.args);
        self.in_flight.fetch_sub(1, Ordering::SeqCst);
        let ms = start.elapsed().as_millis();
        let (ok, code) = match &result {
            Ok(_) => (true, String::new()),
            Err(e) => (false, format!("{:?}", e.code).to_lowercase()),
        };
        log(&format!(
            r#""event":"op","op":{},"id":{},"peer_uid":{uid},"ok":{ok},"code":{},"ms":{ms}"#,
            json_str(&req.op),
            json_str(&req.id),
            json_str(&code)
        ));
        match result {
            Ok(v) => Response {
                id: req.id,
                ok: true,
                result: Some(v),
                error: None,
            },
            Err(e) => fail(req.id, e),
        }
    }
}

fn fail(id: String, e: OpError) -> Response {
    Response {
        id,
        ok: false,
        result: None,
        error: Some(e),
    }
}

fn json_str(s: &str) -> String {
    serde_json::to_string(s).unwrap_or_else(|_| "\"\"".into())
}

/// One JSON line per event on stderr (journald keeps it).
pub fn log(fields: &str) {
    let ts = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    eprintln!(r#"{{"ts":{ts},{fields}}}"#);
}

/// The uid of the process on the other end of the socket (SO_PEERCRED, set by the kernel).
pub fn peer_uid(s: &UnixStream) -> Option<u32> {
    use std::os::fd::AsRawFd;
    let mut cred = libc::ucred {
        pid: 0,
        uid: u32::MAX,
        gid: u32::MAX,
    };
    let mut len = std::mem::size_of::<libc::ucred>() as libc::socklen_t;
    // SAFETY: cred and len are valid for writes of the sizes given; the fd is open.
    let rc = unsafe {
        libc::getsockopt(
            s.as_raw_fd(),
            libc::SOL_SOCKET,
            libc::SO_PEERCRED,
            (&mut cred as *mut libc::ucred).cast(),
            &mut len,
        )
    };
    (rc == 0 && cred.uid != u32::MAX).then_some(cred.uid)
}
