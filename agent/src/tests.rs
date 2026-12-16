//! Behaviour of every operation against a fake system that applies the commands the
//! agent runs to an in-memory account database (and a real temporary directory tree).

use crate::ops::{Config, Ops, hash, parse_repquota, valid_name};
use crate::proto::{Code, OpError, failed};
use crate::server::Server;
use crate::sys::{Sys, User};
use serde_json::{Value, json};
use std::collections::BTreeMap;
use std::os::unix::fs::PermissionsExt;
use std::path::Path;
use std::sync::Mutex;

#[derive(Default)]
struct State {
    users: BTreeMap<String, User>,
    shadow: BTreeMap<String, String>,
    groups: BTreeMap<String, u32>,
    quota: BTreeMap<u32, [u64; 4]>,
    commands: Vec<String>,
    chowns: Vec<(String, u32, u32)>,
    next_uid: u32,
    fail_next: Option<String>,
}

struct Fake(Mutex<State>);

impl Fake {
    fn new() -> Self {
        let mut s = State {
            next_uid: 1001,
            ..Default::default()
        };
        s.groups.insert("anvisweb".into(), 990);
        s.users
            .insert("apache".into(), user("apache", 48, 48, "/usr/share/httpd"));
        s.users.insert("root".into(), user("root", 0, 0, "/root"));
        s.users
            .insert("legacy".into(), user("legacy", 1500, 1500, "/home/legacy"));
        Fake(Mutex::new(s))
    }
    fn st(&self) -> std::sync::MutexGuard<'_, State> {
        self.0.lock().unwrap()
    }
}

fn user(n: &str, uid: u32, gid: u32, home: &str) -> User {
    User {
        name: n.into(),
        uid,
        gid,
        home: home.into(),
        shell: "/bin/bash".into(),
    }
}

impl Sys for Fake {
    fn run(&self, argv: &[&str], stdin: Option<&[u8]>) -> Result<String, OpError> {
        let mut s = self.st();
        s.commands.push(argv.join(" "));
        if let Some(prog) = s.fail_next.take()
            && argv[0].ends_with(&prog)
        {
            return Err(failed(format!("{prog} exited with exit status: 9")));
        }
        let last = argv.last().unwrap().to_string();
        match argv[0] {
            "/usr/sbin/useradd" => {
                let uid = s.next_uid;
                s.next_uid += 1;
                let home = argv[argv.iter().position(|a| *a == "-d").unwrap() + 1];
                let gid = if argv.contains(&"-U") {
                    s.groups.insert(last.clone(), uid);
                    uid
                } else {
                    s.groups[&last]
                };
                s.users.insert(last.clone(), user(&last, uid, gid, home));
                s.shadow.insert(last, "!!".into());
            }
            "/usr/sbin/usermod" => {
                let shell = argv[2].to_string();
                s.users.get_mut(&last).unwrap().shell = shell;
            }
            "/usr/sbin/chpasswd" => {
                let line = String::from_utf8(stdin.unwrap().to_vec()).unwrap();
                let (n, h) = line.trim_end().split_once(':').unwrap();
                s.shadow.insert(n.into(), h.into());
            }
            "/usr/sbin/userdel" => {
                s.users.remove(&last);
                s.shadow.remove(&last);
            }
            "/usr/sbin/setquota" => {
                let uid = s.users[argv[2]].uid;
                let v = [3, 4, 5, 6].map(|i| argv[i].parse().unwrap());
                s.quota.insert(uid, v);
            }
            "/usr/sbin/repquota" => {
                let mut out = String::from(
                    "User,BlockStatus,FileStatus,BlockUsed,BlockSoftLimit,BlockHardLimit,BlockGrace,FileUsed,FileSoftLimit,FileHardLimit,FileGrace\n",
                );
                for (uid, q) in &s.quota {
                    out += &format!(
                        "#{uid},ok,ok,1234,{},{},,56,{},{},\n",
                        q[0], q[1], q[2], q[3]
                    );
                }
                return Ok(out);
            }
            "/usr/bin/pkill" => return Err(failed("pkill exited with exit status: 1")),
            other => panic!("unexpected command {other}"),
        }
        Ok(String::new())
    }
    fn user(&self, name: &str) -> Option<User> {
        self.st().users.get(name).cloned()
    }
    fn group_exists(&self, name: &str) -> bool {
        self.st().groups.contains_key(name)
    }
    fn shadow_hash(&self, name: &str) -> Option<String> {
        self.st().shadow.get(name).cloned()
    }
    fn lchown(&self, p: &Path, uid: u32, gid: u32) -> Result<(), OpError> {
        self.st().chowns.push((p.display().to_string(), uid, gid));
        Ok(())
    }
    fn uid_of(&self, name: &str) -> Option<u32> {
        self.st().users.get(name).map(|u| u.uid)
    }
    fn gid_of(&self, name: &str) -> Option<u32> {
        self.st().groups.get(name).copied()
    }
}

struct T {
    ops: Ops<Fake>,
    dir: tempfile::TempDir,
}

fn setup() -> T {
    let dir = tempfile::tempdir().unwrap();
    let cfg = Config {
        home_base: dir.path().to_path_buf(),
        ..Config::default()
    };
    T {
        ops: Ops {
            cfg,
            sys: Fake::new(),
        },
        dir,
    }
}

impl T {
    fn call(&self, op: &str, a: Value) -> Result<Value, OpError> {
        self.ops.dispatch(op, a)
    }
    fn code(&self, op: &str, a: Value) -> Code {
        self.call(op, a).expect_err("expected an error").code
    }
    fn mode(&self, rel: &str) -> u32 {
        std::fs::metadata(self.dir.path().join(rel))
            .unwrap()
            .permissions()
            .mode()
            & 0o7777
    }
}

#[test]
fn names() {
    for ok in ["uxs1a2b3c", "a", "web-1", "a_b"] {
        assert!(valid_name(ok), "{ok}");
    }
    for bad in [
        "",
        "1abc",
        "Abc",
        "a b",
        "a/b",
        "a.b",
        "../x",
        "a;rm",
        &"a".repeat(33),
    ] {
        assert!(!valid_name(bad), "{bad}");
    }
}

#[test]
fn ensure_creates_account_and_layout() {
    let t = setup();
    let r = t
        .call(
            "account.ensure",
            json!({"name": "uxs1", "password": "s3cret pass"}),
        )
        .unwrap();
    assert_eq!(r["uid"], 1001);
    assert_eq!(r["gid"], 1001);
    let st = t.ops.sys.st();
    assert!(
        st.commands[0].starts_with("/usr/sbin/useradd -M -d "),
        "{}",
        st.commands[0]
    );
    assert!(
        st.commands[0].ends_with("-s /bin/bash -U -G anvisweb uxs1"),
        "{}",
        st.commands[0]
    );
    assert!(st.shadow["uxs1"].starts_with("$6$"));
    assert!(pwhash::unix::verify("s3cret pass", &st.shadow["uxs1"]));
    drop(st);
    assert_eq!(t.mode("uxs1"), 0o751);
    assert_eq!(t.mode("uxs1/data"), 0o705);
    assert_eq!(t.mode("uxs1/data/www"), 0o755);
    assert_eq!(t.mode("uxs1/data/logs"), 0o770);
    assert_eq!(t.mode("uxs1/data/bin-tmp"), 0o700);
    assert_eq!(t.mode("uxs1/data/mod-tmp"), 0o2770);
    let chowns = &t.ops.sys.st().chowns;
    let owner = |suffix: &str| {
        chowns
            .iter()
            .find(|c| c.0.ends_with(suffix))
            .map(|c| (c.1, c.2))
            .unwrap()
    };
    assert_eq!(owner("/uxs1"), (0, 1001)); // root:<account>
    assert_eq!(owner("/uxs1/data"), (1001, 990)); // <account>:web group
    assert_eq!(owner("/mod-tmp"), (48, 1001)); // web user:<account>
}

#[test]
fn ensure_is_idempotent_and_leaves_account_dirs_alone() {
    let t = setup();
    t.call("account.ensure", json!({"name": "uxs1"})).unwrap();
    std::fs::set_permissions(
        t.dir.path().join("uxs1/data/www"),
        std::fs::Permissions::from_mode(0o750),
    )
    .unwrap();
    let r = t
        .call(
            "account.ensure",
            json!({"name": "uxs1", "shell": "/sbin/nologin"}),
        )
        .unwrap();
    assert_eq!(r["uid"], 1001);
    assert_eq!(
        t.mode("uxs1/data/www"),
        0o750,
        "the account's own choice stays"
    );
    let st = t.ops.sys.st();
    assert_eq!(
        st.commands.iter().filter(|c| c.contains("useradd")).count(),
        1
    );
    assert_eq!(st.users["uxs1"].shell, "/sbin/nologin");
}

#[test]
fn ensure_refuses_what_is_not_a_hosting_account() {
    let t = setup();
    assert_eq!(
        t.code("account.ensure", json!({"name": "root"})),
        Code::Refused
    );
    assert_eq!(
        t.code("account.ensure", json!({"name": "apache"})),
        Code::Refused
    );
    assert_eq!(
        t.code("account.ensure", json!({"name": "legacy"})),
        Code::Exists
    );
    assert_eq!(
        t.code("account.ensure", json!({"name": "Bad Name"})),
        Code::Invalid
    );
    assert_eq!(
        t.code(
            "account.ensure",
            json!({"name": "uxs1", "shell": "/bin/evil"})
        ),
        Code::Invalid
    );
    assert_eq!(
        t.code("account.ensure", json!({"name": "uxs1", "uid": 0})),
        Code::Invalid
    );
    assert!(t.ops.sys.st().commands.is_empty());
}

#[test]
fn ensure_refuses_a_symlinked_home() {
    let t = setup();
    std::os::unix::fs::symlink("/etc", t.dir.path().join("uxs1")).unwrap();
    assert_eq!(
        t.code("account.ensure", json!({"name": "uxs1"})),
        Code::Refused
    );
}

#[test]
fn passwords() {
    let t = setup();
    t.call(
        "account.ensure",
        json!({"name": "uxs1", "password": "first one"}),
    )
    .unwrap();
    let v = |p: &str| {
        t.call(
            "account.verify_password",
            json!({"name": "uxs1", "password": p}),
        )
        .unwrap()
    };
    assert_eq!(v("first one")["ok"], true);
    assert_eq!(v("first one")["legacy"], false);
    assert_eq!(v("wrong")["ok"], false);
    assert_eq!(v("")["ok"], false);
    t.call(
        "account.set_password",
        json!({"name": "uxs1", "password": "second one"}),
    )
    .unwrap();
    assert_eq!(v("second one")["ok"], true);
    assert_eq!(v("first one")["ok"], false);
    // unknown and system accounts: "no", not an error
    let r = t
        .call(
            "account.verify_password",
            json!({"name": "nosuch", "password": "x"}),
        )
        .unwrap();
    assert_eq!(r["ok"], false);
    let r = t
        .call(
            "account.verify_password",
            json!({"name": "root", "password": "x"}),
        )
        .unwrap();
    assert_eq!(r["ok"], false);
    assert_eq!(
        t.code(
            "account.set_password",
            json!({"name": "nosuch", "password": "x"})
        ),
        Code::NotFound
    );
    assert_eq!(
        t.code(
            "account.set_password",
            json!({"name": "uxs1", "password": "a\nb"})
        ),
        Code::Invalid
    );
}

#[test]
fn legacy_md5_crypt_hashes_verify_and_are_flagged() {
    let t = setup();
    t.call("account.ensure", json!({"name": "uxs1"})).unwrap();
    // generated with `openssl passwd -1` (test password)
    t.ops
        .sys
        .st()
        .shadow
        .insert("uxs1".into(), "$1$F4nucXmB$BtpV5mFCt4iWEZvMS2O4M/".into());
    let r = t
        .call(
            "account.verify_password",
            json!({"name": "uxs1", "password": "anvis test 123"}),
        )
        .unwrap();
    assert_eq!(r, json!({"ok": true, "legacy": true}));
}

#[test]
fn crypt_vectors_from_openssl() {
    for (pw, h) in [
        ("password", "$1$vBG6TnZB$xhE9em/2./qA2F5v/0HOV."),
        (
            "password",
            "$5$hxKPXP8Z$H05VdIePyUHQU/NizpM7b3bi/d3Ih0FwUKPac1dRxWC",
        ),
        (
            "password",
            "$6$nu3Zb6xb$atpfcELubFvLrJFortPhz.H3qxhTvGrWglewSeGI2bmW4uOQ4m5XMdKxxAmdpKMMvo5dLdHYDPNzMy6NN1QfB1",
        ),
        ("Hello world!", "$1$QIXRGrn$2duTqD7sU3FOgXO9I1xw0."),
        (
            "Hello world!",
            "$6$V3sNQKpx$p8VWckY8JUxIFi6IBbPTBa6hNn0pkxQ3nhCW.rN9vzpVlx1exVA0pM8fIEiV6GRny8InDYMAX.5Y6isaP46d11",
        ),
        (
            "longer password with spaces and ünïcödé 0123456789",
            "$6$ZH7aZgXD$ajWYcCTN/kJacfjHReilNvJzzKmmmlXKA7lKZwvYZKdvrlk/bHSPjLqftlEZUKS1A5kzVz38Ce0UbuV9c/R7B0",
        ),
    ] {
        assert!(pwhash::unix::verify(pw, h), "{h}");
        assert!(!pwhash::unix::verify("x", h), "{h}");
    }
    let h = hash("round trip").unwrap();
    assert!(h.starts_with("$6$") && pwhash::unix::verify("round trip", &h));
}

#[test]
fn an_account_without_a_password_is_neither_locked_nor_usable() {
    let t = setup();
    t.call("account.ensure", json!({"name": "uxs1"})).unwrap();
    assert_eq!(t.ops.sys.st().shadow["uxs1"], "!!");
    t.call("account.unlock", json!({"name": "uxs1"})).unwrap();
    t.call("account.lock", json!({"name": "uxs1"})).unwrap();
    assert_eq!(
        t.ops.sys.st().shadow["uxs1"],
        "!!",
        "no hash to lock or unlock"
    );
    let r = t
        .call(
            "account.verify_password",
            json!({"name": "uxs1", "password": "!"}),
        )
        .unwrap();
    assert_eq!(r["ok"], false);
    t.call(
        "account.set_password",
        json!({"name": "uxs1", "password": "now set"}),
    )
    .unwrap();
    assert!(
        t.ops.sys.st().shadow["uxs1"].starts_with("$6$"),
        "a first password is not locked"
    );
}

#[test]
fn lock_and_unlock_keep_the_password() {
    let t = setup();
    t.call(
        "account.ensure",
        json!({"name": "uxs1", "password": "pw one"}),
    )
    .unwrap();
    let before = t.ops.sys.st().shadow["uxs1"].clone();
    t.call(
        "account.lock",
        json!({"name": "uxs1", "kill_processes": true}),
    )
    .unwrap();
    assert_eq!(t.ops.sys.st().shadow["uxs1"], format!("!{before}"));
    t.call("account.lock", json!({"name": "uxs1"})).unwrap(); // twice: no double "!"
    assert_eq!(t.ops.sys.st().shadow["uxs1"], format!("!{before}"));
    let r = t
        .call(
            "account.verify_password",
            json!({"name": "uxs1", "password": "pw one"}),
        )
        .unwrap();
    assert_eq!(r["ok"], false, "a locked account cannot sign in");
    // a new password on a locked account stays locked
    t.call(
        "account.set_password",
        json!({"name": "uxs1", "password": "pw two"}),
    )
    .unwrap();
    assert!(t.ops.sys.st().shadow["uxs1"].starts_with("!$6$"));
    t.call("account.unlock", json!({"name": "uxs1"})).unwrap();
    let r = t
        .call(
            "account.verify_password",
            json!({"name": "uxs1", "password": "pw two"}),
        )
        .unwrap();
    assert_eq!(r["ok"], true);
}

#[test]
fn delete_removes_everything_and_is_idempotent() {
    let t = setup();
    t.call("account.ensure", json!({"name": "uxs1"})).unwrap();
    std::fs::write(t.dir.path().join("uxs1/data/www/index.html"), "hi").unwrap();
    // a symlink inside the tree must not be followed
    let outside = tempfile::tempdir().unwrap();
    std::fs::write(outside.path().join("keep"), "x").unwrap();
    std::os::unix::fs::symlink(outside.path(), t.dir.path().join("uxs1/data/www/link")).unwrap();
    t.call(
        "quota.set",
        json!({"name": "uxs1", "mount": "/", "block_hard_kb": 2097152, "inode_hard": 100000}),
    )
    .unwrap();

    let r = t
        .call(
            "account.delete",
            json!({"name": "uxs1", "quota_mount": "/"}),
        )
        .unwrap();
    assert_eq!(r["deleted"], true);
    assert!(!t.dir.path().join("uxs1").exists());
    assert!(outside.path().join("keep").exists(), "followed a symlink");
    let st = t.ops.sys.st();
    assert!(!st.users.contains_key("uxs1"));
    assert_eq!(
        st.quota[&1001],
        [0, 0, 0, 0],
        "the uid's limits are cleared for its next owner"
    );
    drop(st);
    assert_eq!(
        t.call("account.delete", json!({"name": "uxs1"})).unwrap()["deleted"],
        false
    );
    assert_eq!(
        t.code("account.delete", json!({"name": "legacy"})),
        Code::Exists
    );
    assert_eq!(
        t.code("account.delete", json!({"name": "root"})),
        Code::Refused
    );
}

#[test]
fn quotas() {
    let t = setup();
    t.call("account.ensure", json!({"name": "uxs1"})).unwrap();
    t.call(
        "quota.set",
        json!({"name": "uxs1", "mount": "/", "block_hard_kb": 1024, "inode_hard": 50}),
    )
    .unwrap();
    let q = t
        .call("quota.get", json!({"name": "uxs1", "mount": "/"}))
        .unwrap();
    assert_eq!(q["block_hard_kb"], 1024);
    assert_eq!(q["block_soft_kb"], 1024);
    assert_eq!(q["inode_hard"], 50);
    assert_eq!(q["block_used_kb"], 1234);
    assert_eq!(
        t.code(
            "quota.set",
            json!({"name": "uxs1", "mount": "x", "block_hard_kb": 1})
        ),
        Code::Invalid
    );
    assert_eq!(
        t.code(
            "quota.set",
            json!({"name": "uxs1", "mount": "/../etc", "block_hard_kb": 1})
        ),
        Code::Invalid
    );
    assert_eq!(
        t.code(
            "quota.set",
            json!({"name": "uxs1", "mount": "/", "block_hard_kb": 10, "block_soft_kb": 20})
        ),
        Code::Invalid
    );
    assert_eq!(
        t.code(
            "quota.set",
            json!({"name": "nosuch", "mount": "/", "block_hard_kb": 1})
        ),
        Code::NotFound
    );
}

#[test]
fn repquota_csv() {
    let csv = "User,BlockStatus,FileStatus,BlockUsed,BlockSoftLimit,BlockHardLimit,BlockGrace,FileUsed,FileSoftLimit,FileHardLimit,FileGrace\n#1001,ok,ok,10,20,30,,4,5,6,\n";
    assert_eq!(parse_repquota(csv, 1001).unwrap()["block_hard_kb"], 30);
    assert!(parse_repquota(csv, 100).is_none());
}

#[test]
fn failures_surface_as_failed() {
    let t = setup();
    t.ops.sys.st().fail_next = Some("useradd".into());
    assert_eq!(
        t.code("account.ensure", json!({"name": "uxs1"})),
        Code::Failed
    );
}

#[test]
fn server_checks_node_shape_and_load() {
    let t = setup();
    let srv = Server::new(t.ops, vec![0], 1);
    let r = srv.handle(br#"{"id":"1","node":"local","op":"ping"}"#, 0);
    assert!(r.ok);
    assert_eq!(r.id, "1");
    let r = srv.handle(br#"{"id":"2","node":"node-7","op":"ping"}"#, 0);
    assert_eq!(r.error.unwrap().code, Code::Unsupported);
    let r = srv.handle(br#"{"id":"3","op":"exec","args":{"cmd":"id"}}"#, 0);
    assert_eq!(r.error.unwrap().code, Code::Unsupported);
    let r = srv.handle(b"not json", 0);
    assert_eq!(r.error.unwrap().code, Code::Invalid);
    let r = srv.handle(
        br#"{"op":"account.lock","args":{"name":"uxs1","extra":1}}"#,
        0,
    );
    assert_eq!(r.error.unwrap().code, Code::Invalid);
}

#[test]
fn socket_round_trip_and_peer_check() {
    use std::io::{BufRead, BufReader, Write};
    use std::os::unix::net::{UnixListener, UnixStream};
    let t = setup();
    let path = t.dir.path().join("agent.sock");
    let me = unsafe { libc::geteuid() };
    let listener = UnixListener::bind(&path).unwrap();
    let srv = std::sync::Arc::new(Server::new(
        Ops {
            cfg: t.ops.cfg.clone(),
            sys: Fake::new(),
        },
        vec![me],
        4,
    ));
    std::thread::spawn(move || srv.serve(listener));
    let mut c = UnixStream::connect(&path).unwrap();
    assert_eq!(crate::server::peer_uid(&c), Some(me));
    c.write_all(b"{\"id\":\"a\",\"op\":\"ping\"}\n{\"id\":\"b\",\"op\":\"ping\"}\n")
        .unwrap();
    let mut r = BufReader::new(c);
    for id in ["a", "b"] {
        let mut line = String::new();
        r.read_line(&mut line).unwrap();
        let v: Value = serde_json::from_str(&line).unwrap();
        assert_eq!(v["id"], id);
        assert_eq!(v["ok"], true);
        assert_eq!(v["result"]["node"], "local");
    }

    // a peer that is not allowed is disconnected without an answer
    let path2 = t.dir.path().join("agent2.sock");
    let listener = UnixListener::bind(&path2).unwrap();
    let srv = std::sync::Arc::new(Server::new(
        Ops {
            cfg: t.ops.cfg.clone(),
            sys: Fake::new(),
        },
        vec![me + 1],
        4,
    ));
    std::thread::spawn(move || srv.serve(listener));
    let mut c = UnixStream::connect(&path2).unwrap();
    let _ = c.write_all(b"{\"op\":\"ping\"}\n");
    let mut line = String::new();
    let n = BufReader::new(c).read_line(&mut line).unwrap_or(0);
    assert_eq!(n, 0, "answered a refused peer: {line}");
}
