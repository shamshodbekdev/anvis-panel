//! The mail and FTP servers' lookup files: one `key:value` line per entry, read by exim
//! (lsearch), Dovecot and proftpd (passwd-file). The agent changes them line by line, so
//! lines it does not manage stay exactly as they are, and every change replaces the whole
//! file at once: a reader sees the old file or the new one, never half of it.

use crate::proto::{OpError, failed, invalid};
use std::fs;
use std::io::Write;
use std::os::unix::fs::{MetadataExt, OpenOptionsExt, PermissionsExt};
use std::path::Path;
use std::sync::Mutex;

/// One writer at a time for all map files (a change often spans several of them).
pub static LOCK: Mutex<()> = Mutex::new(());

/// Owner and mode a file gets when the agent creates it; an existing file keeps its own.
#[derive(Clone, Copy, Debug)]
pub struct NewFile {
    pub uid: u32,
    pub gid: u32,
    pub mode: u32,
}

/// The key of a line: what comes before the first ':' (exim compares it case-blind).
pub fn key(line: &str) -> &str {
    line.split_once(':').map_or(line, |(k, _)| k)
}

/// A field of a map line may not carry what would end or split it.
pub fn clean(field: &str) -> Result<&str, OpError> {
    if field.contains(['\n', '\r', '\0']) {
        return Err(invalid("a value contains a line break"));
    }
    Ok(field)
}

/// Lines of a map file; a missing file has none.
pub fn read(path: &Path) -> Result<Vec<String>, OpError> {
    match fs::read_to_string(path) {
        Ok(s) => Ok(s.lines().map(str::to_owned).collect()),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(Vec::new()),
        Err(e) => Err(failed(format!("{}: {e}", path.display()))),
    }
}

/// Applies `change` to the file's lines and writes the result in place of the file,
/// with the file's owner and mode (or `new` for a file that did not exist). Returns
/// whether anything changed; an unchanged file is not rewritten.
pub fn edit(
    path: &Path,
    new: NewFile,
    change: impl FnOnce(&mut Vec<String>),
) -> Result<bool, OpError> {
    let before = read(path)?;
    let mut lines = before.clone();
    change(&mut lines);
    if lines == before {
        return Ok(false);
    }
    let mut data = lines.join("\n");
    if !data.is_empty() {
        data.push('\n');
    }
    write(path, data.as_bytes(), new)?;
    Ok(true)
}

/// Writes data in place of the file at once, with the file's owner and mode, or `new`
/// for a file that did not exist. A symlink or other non-file is refused.
pub fn write(path: &Path, data: &[u8], new: NewFile) -> Result<(), OpError> {
    let (uid, gid, mode) = match fs::symlink_metadata(path) {
        Ok(m) if m.file_type().is_file() => (m.uid(), m.gid(), m.mode() & 0o7777),
        Ok(_) => return Err(failed(format!("{} is not a regular file", path.display()))),
        Err(_) => (new.uid, new.gid, new.mode),
    };
    let name = path.file_name().unwrap_or_default().to_string_lossy();
    let tmp = path.with_file_name(format!(".{name}.anvis-tmp"));
    let _ = fs::remove_file(&tmp);
    let res = fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&tmp)
        .and_then(|mut f| {
            f.write_all(data)?;
            // owner first, then the mode: a chown can clear set-id bits
            std::os::unix::fs::fchown(&f, Some(uid), Some(gid))?;
            f.set_permissions(fs::Permissions::from_mode(mode))?;
            f.sync_all()
        })
        .and_then(|_| fs::rename(&tmp, path));
    if let Err(e) = res {
        let _ = fs::remove_file(&tmp);
        return Err(failed(format!("{}: {e}", path.display())));
    }
    Ok(())
}

/// Replaces the line with this key (case-blind), or adds it at the end.
pub fn upsert(lines: &mut Vec<String>, k: &str, line: String) {
    match lines.iter().position(|l| key(l).eq_ignore_ascii_case(k)) {
        Some(i) => lines[i] = line,
        None => lines.push(line),
    }
}

/// Removes the line with this key (case-blind).
pub fn remove(lines: &mut Vec<String>, k: &str) {
    lines.retain(|l| !key(l).eq_ignore_ascii_case(k));
}

#[cfg(test)]
mod tests {
    use super::*;

    fn me() -> NewFile {
        NewFile {
            uid: unsafe { libc::geteuid() },
            gid: unsafe { libc::getegid() },
            mode: 0o640,
        }
    }

    #[test]
    fn edits_lines_and_keeps_the_rest() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("passwd");
        fs::write(&p, "a@x.uz:1:1:0:/h/a:no\n# kept\nB@x.uz:1:1:0:/h/b:no\n").unwrap();
        fs::set_permissions(&p, fs::Permissions::from_mode(0o600)).unwrap();
        let changed = edit(&p, me(), |l| {
            upsert(l, "b@x.uz", "b@x.uz:1:1:5:/h/b:yes".into());
            upsert(l, "c@x.uz", "c@x.uz:1:1:0:/h/c:no".into());
            remove(l, "A@X.UZ");
        })
        .unwrap();
        assert!(changed);
        assert_eq!(
            fs::read_to_string(&p).unwrap(),
            "# kept\nb@x.uz:1:1:5:/h/b:yes\nc@x.uz:1:1:0:/h/c:no\n"
        );
        assert_eq!(fs::metadata(&p).unwrap().mode() & 0o777, 0o600, "mode kept");
        assert!(!dir.path().join(".passwd.anvis-tmp").exists());
    }

    #[test]
    fn creates_a_missing_file_with_its_mode_and_skips_no_ops() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("domains");
        assert!(!edit(&p, me(), |_| {}).unwrap(), "nothing to write");
        assert!(!p.exists());
        edit(&p, me(), |l| {
            upsert(l, "x.uz", "x.uz:x.uz:/dev/null:no".into())
        })
        .unwrap();
        assert_eq!(fs::metadata(&p).unwrap().mode() & 0o777, 0o640);
        let before = fs::metadata(&p).unwrap().ino();
        assert!(
            !edit(&p, me(), |l| upsert(
                l,
                "x.uz",
                "x.uz:x.uz:/dev/null:no".into()
            ))
            .unwrap()
        );
        assert_eq!(
            fs::metadata(&p).unwrap().ino(),
            before,
            "unchanged file not rewritten"
        );
        edit(&p, me(), |l| remove(l, "x.uz")).unwrap();
        assert_eq!(fs::read_to_string(&p).unwrap(), "");
    }

    #[test]
    fn refuses_a_symlink_and_line_breaks() {
        let dir = tempfile::tempdir().unwrap();
        let target = dir.path().join("target");
        fs::write(&target, "x\n").unwrap();
        let link = dir.path().join("link");
        std::os::unix::fs::symlink(&target, &link).unwrap();
        assert!(edit(&link, me(), |l| l.clear()).is_err());
        assert_eq!(fs::read_to_string(&target).unwrap(), "x\n");
        assert!(clean("a\nb").is_err() && clean("a:b").is_ok());
    }
}
