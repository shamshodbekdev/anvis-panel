//! The file manager's operations. They run in a helper process (`anvis-agent
//! file-helper`) whose uid, gid and supplementary groups are the account's, so the
//! kernel's own permission checks keep an account inside what it may touch: another
//! account's data directory is closed to it like it is over SSH or from PHP. The paths
//! are also confined here, as the panel shows them: "/www/site.uz" is inside the
//! account's home, ".." is refused.
//!
//! Bulk data never crosses the agent's socket: a download is the helper's stdout, an
//! upload its stdin, both connected by the agent to files of the control plane's spool.
//! The result (or the error) is one JSON line on the helper's stderr.

use crate::proto::{Code, OpError, failed, invalid, not_found};
use serde::Deserialize;
use serde_json::{Value, json};
use std::ffi::CString;
use std::fs;
use std::io::{Read, Write};
use std::os::unix::ffi::OsStrExt;
use std::os::unix::fs::{DirBuilderExt, MetadataExt, OpenOptionsExt, PermissionsExt};
use std::path::{Component, Path, PathBuf};
use std::process::{Command, Stdio};

/// Entries a listing returns at most.
pub const MAX_LIST: usize = 10_000;
const MAX_PATH: usize = 4096;

#[derive(Deserialize, Debug)]
#[serde(tag = "op", rename_all = "snake_case", deny_unknown_fields)]
pub enum Req {
    List {
        path: String,
    },
    Mkdir {
        path: String,
    },
    /// An empty file (0644) where nothing is yet: never replaces.
    Touch {
        path: String,
    },
    Rename {
        from: String,
        to: String,
    },
    Copy {
        from: String,
        to: String,
    },
    Chmod {
        path: String,
        mode: u32,
    },
    Delete {
        paths: Vec<String>,
    },
    /// The file's bytes to the output, if it has at most `max`.
    Read {
        path: String,
        max: u64,
    },
    /// The input's bytes (at most `max`) in place of the file, at once.
    Write {
        path: String,
        max: u64,
    },
    Zip {
        paths: Vec<String>,
        to: String,
    },
    Extract {
        path: String,
        to: String,
    },
}

/// What the helper is asked: the account's home and the operation.
#[derive(Deserialize, Debug)]
#[serde(deny_unknown_fields)]
pub struct Job {
    pub home: PathBuf,
    pub req: Req,
}

fn io_err(p: &Path, e: std::io::Error) -> OpError {
    use std::io::ErrorKind::*;
    let msg = format!("{}: {e}", p.display());
    match e.kind() {
        NotFound => not_found(msg),
        AlreadyExists => OpError {
            code: Code::Exists,
            message: msg,
        },
        PermissionDenied => OpError {
            code: Code::Refused,
            message: msg,
        },
        _ => failed(msg),
    }
}

/// The path inside home that p names as the panel shows it ("/www/a.uz" or "www/a.uz").
pub fn resolve(home: &Path, p: &str) -> Result<PathBuf, OpError> {
    if p.len() > MAX_PATH || p.contains('\0') {
        return Err(invalid("path: at most 4096 bytes, no NUL"));
    }
    let mut out = home.to_path_buf();
    for c in Path::new(p).components() {
        match c {
            Component::Normal(x) => out.push(x),
            Component::RootDir | Component::CurDir => {}
            Component::ParentDir | Component::Prefix(_) => {
                return Err(invalid(format!("path {p:?}: \"..\" is not allowed")));
            }
        }
    }
    Ok(out)
}

/// Like resolve, but never the home itself.
fn resolve_in(home: &Path, p: &str) -> Result<PathBuf, OpError> {
    let r = resolve(home, p)?;
    if r == home {
        return Err(invalid("the home directory itself cannot be changed"));
    }
    Ok(r)
}

/// The path as given to a command run in the home: "./www/a.uz" (never an option).
fn dotted(home: &Path, p: &Path) -> PathBuf {
    Path::new(".").join(p.strip_prefix(home).unwrap_or(p))
}

fn kind(m: &fs::Metadata) -> &'static str {
    let t = m.file_type();
    if t.is_symlink() {
        "link"
    } else if t.is_dir() {
        "dir"
    } else if t.is_file() {
        "file"
    } else {
        "other"
    }
}

fn list(home: &Path, path: &str) -> Result<Value, OpError> {
    let dir = resolve(home, path)?;
    let rd = fs::read_dir(&dir).map_err(|e| io_err(&dir, e))?;
    let mut items = Vec::new();
    let mut truncated = false;
    for e in rd {
        let e = e.map_err(|e| io_err(&dir, e))?;
        if items.len() == MAX_LIST {
            truncated = true;
            break;
        }
        let Ok(m) = e.path().symlink_metadata() else {
            continue; // removed meanwhile
        };
        let mut it = json!({
            "name": e.file_name().to_string_lossy(),
            "type": kind(&m),
            "size": m.len(),
            "mode": m.mode() & 0o7777,
            "mtime": m.mtime(),
        });
        if m.file_type().is_symlink()
            && let Ok(t) = fs::read_link(e.path())
        {
            it["target"] = json!(t.to_string_lossy());
        }
        items.push(it);
    }
    items.sort_by(|a, b| a["name"].as_str().cmp(&b["name"].as_str()));
    Ok(json!({"items": items, "truncated": truncated}))
}

fn touch(home: &Path, path: &str) -> Result<Value, OpError> {
    let p = resolve_in(home, path)?;
    if p.file_name().is_none() {
        return Err(invalid("path: a file name"));
    }
    fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o644)
        .custom_flags(libc::O_NOFOLLOW)
        .open(&p)
        .map_err(|e| io_err(&p, e))?;
    Ok(json!({}))
}

fn mkdir(home: &Path, path: &str) -> Result<Value, OpError> {
    let p = resolve_in(home, path)?;
    fs::DirBuilder::new()
        .mode(0o755)
        .create(&p)
        .map_err(|e| io_err(&p, e))?;
    Ok(json!({}))
}

/// rename(2) that never replaces what is at `to`.
fn rename_noreplace(from: &Path, to: &Path) -> std::io::Result<()> {
    let f = CString::new(from.as_os_str().as_bytes())?;
    let t = CString::new(to.as_os_str().as_bytes())?;
    // SAFETY: both paths are valid NUL-terminated strings for the duration of the call.
    let r = unsafe {
        libc::syscall(
            libc::SYS_renameat2,
            libc::AT_FDCWD,
            f.as_ptr(),
            libc::AT_FDCWD,
            t.as_ptr(),
            libc::RENAME_NOREPLACE,
        )
    };
    if r == 0 {
        Ok(())
    } else {
        Err(std::io::Error::last_os_error())
    }
}

fn rename(home: &Path, from: &str, to: &str) -> Result<Value, OpError> {
    let (f, t) = (resolve_in(home, from)?, resolve_in(home, to)?);
    if t.starts_with(&f) {
        return Err(invalid("a directory cannot move into itself"));
    }
    rename_noreplace(&f, &t).map_err(|e| io_err(&t, e))?;
    Ok(json!({}))
}

fn copy_tree(from: &Path, to: &Path) -> Result<u64, OpError> {
    let m = from.symlink_metadata().map_err(|e| io_err(from, e))?;
    let t = m.file_type();
    if t.is_symlink() {
        let target = fs::read_link(from).map_err(|e| io_err(from, e))?;
        std::os::unix::fs::symlink(target, to).map_err(|e| io_err(to, e))?;
        Ok(1)
    } else if t.is_dir() {
        fs::DirBuilder::new()
            .mode(0o700)
            .create(to)
            .map_err(|e| io_err(to, e))?;
        let mut n = 1;
        for e in fs::read_dir(from).map_err(|e| io_err(from, e))? {
            let e = e.map_err(|e| io_err(from, e))?;
            n += copy_tree(&e.path(), &to.join(e.file_name()))?;
        }
        fs::set_permissions(to, fs::Permissions::from_mode(m.mode() & 0o777))
            .map_err(|e| io_err(to, e))?;
        Ok(n)
    } else if t.is_file() {
        let mut src = fs::File::open(from).map_err(|e| io_err(from, e))?;
        let mut dst = fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(m.mode() & 0o777)
            .open(to)
            .map_err(|e| io_err(to, e))?;
        std::io::copy(&mut src, &mut dst).map_err(|e| io_err(to, e))?;
        Ok(1)
    } else {
        Ok(0) // sockets, fifos, devices are not copied
    }
}

fn copy(home: &Path, from: &str, to: &str) -> Result<Value, OpError> {
    let (f, t) = (resolve_in(home, from)?, resolve_in(home, to)?);
    if t.starts_with(&f) {
        return Err(invalid("a directory cannot be copied into itself"));
    }
    if t.symlink_metadata().is_ok() {
        return Err(io_err(&t, std::io::ErrorKind::AlreadyExists.into()));
    }
    let n = copy_tree(&f, &t)?;
    Ok(json!({"copied": n}))
}

fn chmod(home: &Path, path: &str, mode: u32) -> Result<Value, OpError> {
    if mode > 0o777 {
        return Err(invalid("mode: permission bits only (at most 0777)"));
    }
    let p = resolve_in(home, path)?;
    let m = p.symlink_metadata().map_err(|e| io_err(&p, e))?;
    if m.file_type().is_symlink() {
        return Err(invalid("a symbolic link has no mode of its own"));
    }
    fs::set_permissions(&p, fs::Permissions::from_mode(mode)).map_err(|e| io_err(&p, e))?;
    Ok(json!({}))
}

fn delete(home: &Path, paths: &[String]) -> Result<Value, OpError> {
    if paths.is_empty() || paths.len() > 1000 {
        return Err(invalid("paths: 1-1000"));
    }
    let resolved = paths
        .iter()
        .map(|p| resolve_in(home, p))
        .collect::<Result<Vec<_>, _>>()?;
    let mut n = 0;
    for p in resolved {
        let m = match p.symlink_metadata() {
            Ok(m) => m,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => continue,
            Err(e) => return Err(io_err(&p, e)),
        };
        // a link goes, never what it points to
        let r = if m.file_type().is_dir() {
            fs::remove_dir_all(&p)
        } else {
            fs::remove_file(&p)
        };
        r.map_err(|e| io_err(&p, e))?;
        n += 1;
    }
    Ok(json!({"deleted": n}))
}

fn read(home: &Path, path: &str, max: u64, out: &mut dyn Write) -> Result<Value, OpError> {
    let p = resolve_in(home, path)?;
    let mut f = fs::File::open(&p).map_err(|e| io_err(&p, e))?;
    let m = f.metadata().map_err(|e| io_err(&p, e))?;
    if !m.is_file() {
        return Err(invalid(format!("{path}: not a file")));
    }
    if m.len() > max {
        return Err(invalid(format!("{path}: larger than {max} bytes")));
    }
    // a file that grows meanwhile is cut at max
    let n = std::io::copy(&mut (&mut f).take(max), out).map_err(|e| io_err(&p, e))?;
    out.flush().map_err(|e| io_err(&p, e))?;
    Ok(json!({"size": n}))
}

fn write(home: &Path, path: &str, max: u64, input: &mut dyn Read) -> Result<Value, OpError> {
    let p = resolve_in(home, path)?;
    let (dir, name) = match (p.parent(), p.file_name()) {
        (Some(d), Some(n)) => (d, n.to_string_lossy()),
        _ => return Err(invalid("path: a file name")),
    };
    let mode = match p.symlink_metadata() {
        Ok(m) if m.is_file() => m.mode() & 0o777,
        Ok(_) => return Err(invalid(format!("{path}: not a file"))),
        Err(_) => 0o644,
    };
    let tmp = dir.join(format!(".{name}.anvis-{}", std::process::id()));
    let res = (|| {
        let mut f = fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&tmp)?;
        let n = std::io::copy(&mut input.take(max + 1), &mut f)?;
        if n > max {
            return Err(std::io::Error::other(format!("larger than {max} bytes")));
        }
        f.set_permissions(fs::Permissions::from_mode(mode))?;
        f.sync_all()?;
        fs::rename(&tmp, &p)?;
        Ok(n)
    })();
    match res {
        Ok(n) => Ok(json!({"size": n})),
        Err(e) => {
            let _ = fs::remove_file(&tmp);
            if e.kind() == std::io::ErrorKind::Other {
                return Err(invalid(format!("{path}: {e}")));
            }
            Err(io_err(&p, e))
        }
    }
}

/// Runs an archiver in the home, as the account; its output is not the caller's.
fn tool(home: &Path, argv: &[&std::ffi::OsStr]) -> Result<(), OpError> {
    let out = Command::new(argv[0])
        .args(&argv[1..])
        .current_dir(home)
        .env_clear()
        .env("PATH", "/usr/bin:/bin")
        .env("LC_ALL", "C")
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .output()
        .map_err(|e| failed(format!("{}: {e}", argv[0].to_string_lossy())))?;
    if !out.status.success() {
        let err = String::from_utf8_lossy(&out.stderr);
        let last = err.lines().last().unwrap_or_default();
        return Err(failed(format!(
            "{} exited with {}: {last}",
            argv[0].to_string_lossy(),
            out.status
        )));
    }
    Ok(())
}

fn zip(home: &Path, paths: &[String], to: &str) -> Result<Value, OpError> {
    if paths.is_empty() || paths.len() > 1000 {
        return Err(invalid("paths: 1-1000"));
    }
    let t = resolve_in(home, to)?;
    if !to.to_ascii_lowercase().ends_with(".zip") {
        return Err(invalid("to: a .zip file"));
    }
    if t.symlink_metadata().is_ok() {
        return Err(io_err(&t, std::io::ErrorKind::AlreadyExists.into()));
    }
    let items = paths
        .iter()
        .map(|p| resolve_in(home, p).map(|r| dotted(home, &r)))
        .collect::<Result<Vec<_>, _>>()?;
    let target = dotted(home, &t);
    // -y: links are stored as links, never followed out of the tree
    let mut argv: Vec<&std::ffi::OsStr> = vec![
        "/usr/bin/zip".as_ref(),
        "-r".as_ref(),
        "-y".as_ref(),
        "-q".as_ref(),
    ];
    argv.push(target.as_os_str());
    argv.extend(items.iter().map(|p| p.as_os_str()));
    tool(home, &argv)?;
    let size = t.metadata().map(|m| m.len()).unwrap_or(0);
    Ok(json!({"size": size}))
}

fn extract(home: &Path, path: &str, to: &str) -> Result<Value, OpError> {
    let a = resolve_in(home, path)?;
    let d = resolve(home, to)?;
    if !d.is_dir() {
        fs::DirBuilder::new()
            .mode(0o755)
            .recursive(true)
            .create(&d)
            .map_err(|e| io_err(&d, e))?;
    }
    let (arch, dest) = (dotted(home, &a), dotted(home, &d));
    let lower = path.to_ascii_lowercase();
    let argv: Vec<&std::ffi::OsStr> = if lower.ends_with(".zip") {
        // -n: never overwrite; unzip skips members with ".." or a leading "/"
        vec![
            "/usr/bin/unzip".as_ref(),
            "-n".as_ref(),
            "-q".as_ref(),
            arch.as_os_str(),
            "-d".as_ref(),
            dest.as_os_str(),
        ]
    } else if [
        ".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar.xz", ".txz",
    ]
    .iter()
    .any(|s| lower.ends_with(s))
    {
        // GNU tar drops a leading "/" and refuses members with ".."
        vec![
            "/usr/bin/tar".as_ref(),
            "-x".as_ref(),
            "--no-same-owner".as_ref(),
            "--keep-old-files".as_ref(),
            "-f".as_ref(),
            arch.as_os_str(),
            "-C".as_ref(),
            dest.as_os_str(),
        ]
    } else {
        return Err(invalid(
            "path: a .zip, .tar, .tar.gz, .tar.bz2 or .tar.xz archive",
        ));
    };
    // the tool refusing members is about the archive the account gave, not the server:
    // the account is told so (and the panel does not log it as its own failure)
    tool(home, &argv).map_err(|e| {
        if e.message.contains(" exited with ") {
            invalid(
                "path: some members were not unpacked (names or links leading out of the folder, \
                 files that already exist, or a damaged archive)",
            )
        } else {
            e
        }
    })?;
    Ok(json!({}))
}

/// Does what job asks, in the calling process (the helper, or a test).
pub fn exec(job: Job, input: &mut dyn Read, output: &mut dyn Write) -> Result<Value, OpError> {
    let h = job.home.as_path();
    if !h.is_absolute() {
        return Err(invalid("home: an absolute path"));
    }
    match job.req {
        Req::List { path } => list(h, &path),
        Req::Mkdir { path } => mkdir(h, &path),
        Req::Touch { path } => touch(h, &path),
        Req::Rename { from, to } => rename(h, &from, &to),
        Req::Copy { from, to } => copy(h, &from, &to),
        Req::Chmod { path, mode } => chmod(h, &path, mode),
        Req::Delete { paths } => delete(h, &paths),
        Req::Read { path, max } => read(h, &path, max, output),
        Req::Write { path, max } => write(h, &path, max, input),
        Req::Zip { paths, to } => zip(h, &paths, &to),
        Req::Extract { path, to } => extract(h, &path, &to),
    }
}

/// `anvis-agent file-helper`: the job in ANVIS_FILE_JOB, data on stdin/stdout, the
/// answer as one JSON line on stderr. Started by the agent as the account.
pub fn helper_main() -> i32 {
    let answer = match std::env::var("ANVIS_FILE_JOB")
        .map_err(|_| invalid("ANVIS_FILE_JOB is not set"))
        .and_then(|j| serde_json::from_str::<Job>(&j).map_err(|e| invalid(format!("job: {e}"))))
    {
        Ok(job) => {
            // SAFETY: umask has no preconditions.
            unsafe { libc::umask(0o022) };
            exec(
                job,
                &mut std::io::stdin().lock(),
                &mut std::io::stdout().lock(),
            )
        }
        Err(e) => Err(e),
    };
    let (line, code) = match answer {
        Ok(v) => (json!({"ok": true, "result": v}), 0),
        Err(e) => (json!({"ok": false, "error": e}), 1),
    };
    let _ = writeln!(std::io::stderr(), "{line}");
    code
}

/// Reads the helper's answer line.
pub fn answer(stderr: &str) -> Result<Value, OpError> {
    let line = stderr.lines().rev().find(|l| l.starts_with('{'));
    let v: Value = line
        .and_then(|l| serde_json::from_str(l).ok())
        .ok_or_else(|| failed(format!("file helper: {}", stderr.trim())))?;
    if v["ok"] == true {
        return Ok(v["result"].clone());
    }
    let code: Code = serde_json::from_value(v["error"]["code"].clone()).unwrap_or(Code::Failed);
    Err(OpError {
        code,
        message: v["error"]["message"].as_str().unwrap_or("").to_owned(),
    })
}

// ---- the agent's side: as root, it starts the helper as the account -------------------

use crate::ops::Ops;
use crate::sys::Sys;

#[derive(Clone, Debug)]
pub struct FileConfig {
    /// The control plane's spool: downloads are written here for it, uploads read
    /// from here. Its owner owns the files in it.
    pub spool: String,
    /// The largest file moved in either direction.
    pub max_bytes: u64,
}

impl Default for FileConfig {
    fn default() -> Self {
        FileConfig {
            spool: "/var/lib/anvis/spool".into(),
            max_bytes: 2 << 30,
        }
    }
}

/// Spool file names: what the control plane makes, a random token.
fn valid_spool_name(n: &str) -> bool {
    (16..=64).contains(&n.len())
        && n.bytes()
            .all(|c| c.is_ascii_alphanumeric() || c == b'-' || c == b'_')
}

impl<S: Sys> Ops<S> {
    /// The spool directory and its owner (uid, gid).
    fn spool(&self) -> Result<(PathBuf, u32, u32), OpError> {
        let dir = PathBuf::from(&self.cfg.files.spool);
        let m = dir
            .symlink_metadata()
            .map_err(|e| failed(format!("{}: {e}", dir.display())))?;
        if !m.is_dir() {
            return Err(failed(format!("{} is not a directory", dir.display())));
        }
        Ok((dir, m.uid(), m.gid()))
    }

    /// file.<name>: `a` holds the account and the operation's own fields.
    pub(crate) fn file_op(&self, name: &str, a: Value) -> Result<Value, OpError> {
        let Value::Object(mut a) = a else {
            return Err(invalid("arguments: an object"));
        };
        let account = match a.remove("account") {
            Some(Value::String(s)) => s,
            _ => return Err(invalid("account: required")),
        };
        let u = self.must(&account)?;
        let spool = match name {
            "download" | "upload" => match a.remove("spool") {
                Some(Value::String(s)) if valid_spool_name(&s) => Some(s),
                _ => return Err(invalid("spool: the control plane's file name")),
            },
            _ => None,
        };
        let op = match name {
            "download" => "read",
            "upload" => "write",
            "list" | "mkdir" | "touch" | "rename" | "copy" | "chmod" | "delete" | "zip"
            | "extract" => name,
            _ => {
                return Err(OpError::new(
                    Code::Unsupported,
                    format!("unknown operation file.{name}"),
                ));
            }
        };
        a.insert("op".into(), json!(op));
        if spool.is_some() {
            a.insert("max".into(), json!(self.cfg.files.max_bytes));
        }
        let job = json!({"home": self.home_of(&u.name), "req": a});
        // malformed arguments are refused here, before anything starts
        serde_json::from_value::<Job>(job.clone()).map_err(|e| invalid(e.to_string()))?;
        let job = job.to_string();

        let (mut input, mut output, mut made) = (None, None, None);
        if let Some(n) = &spool {
            let (dir, uid, gid) = self.spool()?;
            let path = dir.join(n);
            if name == "download" {
                let f = fs::OpenOptions::new()
                    .write(true)
                    .create_new(true)
                    .mode(0o600)
                    .custom_flags(libc::O_NOFOLLOW)
                    .open(&path)
                    .map_err(|e| io_err(&path, e))?;
                // the control plane's file, not root's
                std::os::unix::fs::fchown(&f, Some(uid), Some(gid))
                    .map_err(|e| io_err(&path, e))?;
                output = Some(f);
                made = Some(path);
            } else {
                let f = fs::OpenOptions::new()
                    .read(true)
                    .custom_flags(libc::O_NOFOLLOW)
                    .open(&path)
                    .map_err(|e| io_err(&path, e))?;
                let m = f.metadata().map_err(|e| io_err(&path, e))?;
                if !m.is_file() || m.uid() != uid {
                    return Err(OpError::new(
                        Code::Refused,
                        format!("{n}: not a file of the spool's owner"),
                    ));
                }
                input = Some(f);
                made = Some(path);
            }
        }
        let res = self.sys.file_helper(&u, &job, input, output);
        if let Some(p) = made
            && (name == "upload" || res.is_err())
        {
            // an upload is spent; a failed download leaves nothing behind
            let _ = fs::remove_file(p);
        }
        res
    }
}
