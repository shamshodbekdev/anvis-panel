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
    /// servers (by pid file name) that are not running / never start new workers
    stopped: Vec<String>,
    stuck: Vec<String>,
    /// SQL the agent sent to mysql, and canned answers (by a part of the statement)
    sql: Vec<String>,
    sql_replies: Vec<(String, String)>,
    /// processes the guard sees
    procs: Vec<crate::guard::ProcSample>,
    /// docker: containers (name → fixed label, limits label, running) and networks
    containers: BTreeMap<String, (String, String, bool)>,
    networks: Vec<String>,
    /// group members (group, account)
    members: std::collections::BTreeSet<(String, String)>,
}

struct Fake(Mutex<State>);

/// A stand-in for the docker CLI: what container.rs asks of it.
fn docker(s: &mut State, argv: &[&str]) -> Result<String, OpError> {
    let last = argv.last().unwrap().to_string();
    let flag = |name: &str| {
        argv.iter()
            .find_map(|a| a.strip_prefix(&format!("--{name}=")))
            .map(str::to_string)
    };
    let label = |k: &str| {
        argv.iter()
            .find_map(|a| a.strip_prefix(&format!("--label=anvis.{k}=")))
            .unwrap_or_default()
            .to_string()
    };
    match argv[1] {
        "network" if argv[2] == "inspect" => {
            if s.networks.contains(&last) {
                Ok(last)
            } else {
                Err(failed("Error: No such network"))
            }
        }
        "network" => {
            s.networks.push(last);
            Ok(String::new())
        }
        "inspect" => match s.containers.get(&last) {
            Some((f, l, r)) => Ok(format!("{f} {l} {r}")),
            None => Err(failed(format!("Error: No such object: {last}"))),
        },
        "run" | "create" => {
            let name = flag("name").unwrap();
            assert!(!s.containers.contains_key(&name), "{name} exists");
            s.containers
                .insert(name, (label("fixed"), label("limits"), argv[1] == "run"));
            Ok("0123abcd".into())
        }
        "rm" => match s.containers.remove(&last) {
            Some(_) => Ok(last),
            None => Err(failed(format!("Error: No such container: {last}"))),
        },
        "start" | "stop" => {
            s.containers.get_mut(&last).unwrap().2 = argv[1] == "start";
            Ok(last)
        }
        "update" => Ok(last),
        "exec" if argv.contains(&"/bin/sh") => Ok("line 1\nline 2\n".into()),
        "exec" => {
            let at = argv.iter().position(|a| *a == "ctl").unwrap();
            match argv[at + 1] {
                "reload" => Ok("ok".into()),
                "status" => Ok(r#"{"ok": true, "procs": [{"name": "bot", "running": true, "pid": 9, "since": 1, "restarts": 0}]}"#.into()),
                "restart" if argv[at + 2] == "bot" => Ok("ok".into()),
                _ => Err(failed("no such program: x")),
            }
        }
        "stats" => Ok(r#"{"CPUPerc":"1.5%","MemUsage":"20MiB / 512MiB","MemPerc":"3.9%","PIDs":"7","BlockIO":"0B / 0B","NetIO":"0B / 0B"}"#.into()),
        other => panic!("unexpected docker {other}"),
    }
}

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
        // the next run of the named program fails
        if let Some(prog) = s.fail_next.clone()
            && argv[0].ends_with(&prog)
        {
            s.fail_next = None;
            return Err(failed(format!("{prog} exited with exit status: 9")));
        }
        let last = argv.last().unwrap().to_string();
        match argv[0] {
            c if c.ends_with("/sbin/lvectl") || c.ends_with("/sbin/cagefsctl") => {}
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
            "/usr/sbin/groupadd" => {
                s.groups.insert(last, 990);
            }
            "/usr/bin/gpasswd" => {
                let m = (last, argv[2].to_string());
                if argv[1] == "-a" {
                    s.members.insert(m);
                } else if !s.members.remove(&m) {
                    return Err(failed(format!("user {} is not a member of {}", m.1, m.0)));
                }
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
            "/usr/bin/mysql" => {
                assert_eq!(argv[1], "--defaults-file=/root/.my.cnf");
                let text = String::from_utf8(stdin.unwrap().to_vec()).unwrap();
                s.sql.push(text.clone());
                let reply = s
                    .sql_replies
                    .iter()
                    .find(|(k, _)| text.contains(k.as_str()));
                return Ok(reply.map(|(_, v)| v.clone()).unwrap_or_default());
            }
            "/usr/bin/pkill" => return Err(failed("pkill exited with exit status: 1")),
            "/usr/sbin/nginx" | "/usr/sbin/httpd" => {}
            // x509 -pubkey / pkey -pubout: the fake PEM carries its public key in a
            // "pub:" body line
            // the panel's certificate: its names, and whether it ends soon ("pubSoon")
            "/usr/bin/openssl" if argv.contains(&"-checkend") => {
                let text = String::from_utf8_lossy(stdin.unwrap_or_default()).to_string();
                return if text.contains("pubSoon") {
                    Err(failed("Certificate will expire"))
                } else {
                    Ok("Certificate will not expire".into())
                };
            }
            "/usr/bin/openssl" if argv.contains(&"subjectAltName") => {
                return Ok("X509v3 Subject Alternative Name: \n    DNS:panel.example.uz".into());
            }
            "/usr/bin/openssl" if argv[1] == "x509" || argv[1] == "pkey" => {
                let text = String::from_utf8_lossy(stdin.unwrap_or_default()).to_string();
                return match text.lines().find(|l| l.starts_with("pub")) {
                    Some(p) => Ok(p.to_string()),
                    None => Err(failed("unable to load")),
                };
            }
            "/usr/bin/openssl" if argv[1] == "genpkey" => {
                return Ok(
                    "-----BEGIN PRIVATE KEY-----\npub:FAKEKEY\n-----END PRIVATE KEY-----\n".into(),
                );
            }
            "/usr/bin/openssl" => {
                let at = |flag: &str| argv[argv.iter().position(|a| *a == flag).unwrap() + 1];
                std::fs::write(at("-keyout"), "KEY").unwrap();
                std::fs::write(at("-out"), "CRT").unwrap();
            }
            "/usr/sbin/runuser" => match argv[4] {
                // runuser -u <account> -- /usr/bin/mkdir -p -- <dir>
                "/usr/bin/mkdir" => std::fs::create_dir_all(&last).unwrap(),
                // runuser -u <account> -- /usr/bin/tee -- <file>: stdin into the file
                "/usr/bin/tee" => std::fs::write(&last, stdin.unwrap_or_default()).unwrap(),
                // runuser -u <account> -- /usr/bin/ln -- <file> <link>
                "/usr/bin/ln" => std::fs::hard_link(argv[6], argv[7]).unwrap(),
                // runuser -u <account> -- /usr/bin/rm -rf --one-file-system -- <dir>
                "/usr/bin/rm" => std::fs::remove_dir_all(&last).unwrap(),
                // runuser -u postgres -- /usr/bin/psql … -d <db>: the SQL, with the database
                "/usr/bin/psql" => {
                    let text = String::from_utf8(stdin.unwrap().to_vec()).unwrap();
                    s.sql.push(format!("[{last}] {text}"));
                    let reply = s
                        .sql_replies
                        .iter()
                        .find(|(k, _)| text.contains(k.as_str()));
                    return Ok(reply.map(|(_, v)| v.clone()).unwrap_or_default());
                }
                other => panic!("unexpected runuser {other}"),
            },
            "/usr/bin/docker" => return docker(&mut s, argv),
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
    /// Every reload of a server starts a new worker generation (pid 100 + reloads); the
    /// previous generation lingers as "shutting down" unless the server is stuck.
    fn file_helper(
        &self,
        u: &User,
        job: &str,
        input: Option<std::fs::File>,
        output: Option<std::fs::File>,
    ) -> Result<Value, OpError> {
        // in this process, as the test's user: what the helper would run as the account
        self.st().commands.push(format!("file-helper as {}", u.uid));
        let job: crate::files::Job = serde_json::from_str(job).expect("the job the helper gets");
        let mut inp: Box<dyn std::io::Read> = match input {
            Some(f) => Box::new(f),
            None => Box::new(std::io::empty()),
        };
        let mut out: Box<dyn std::io::Write> = match output {
            Some(f) => Box::new(f),
            None => Box::new(std::io::sink()),
        };
        crate::files::exec(job, &mut inp, &mut out)
    }

    fn processes(&self) -> Vec<crate::guard::ProcSample> {
        self.st().procs.clone()
    }

    fn clock_ticks(&self) -> u64 {
        100
    }

    fn children(&self, pidfile: &str) -> Option<Vec<(u32, String)>> {
        let s = self.st();
        let prog = if pidfile.contains("nginx") {
            "/usr/sbin/nginx -s reload"
        } else {
            "/usr/sbin/httpd -k graceful"
        };
        if s.stopped.iter().any(|p| pidfile.contains(p.as_str())) {
            return None;
        }
        if s.stuck.iter().any(|p| pidfile.contains(p.as_str())) {
            return Some(vec![(100, "worker process".into())]);
        }
        let generation = s.commands.iter().filter(|c| *c == prog).count() as u32;
        let mut out = vec![(100 + generation, "worker process".to_string())];
        if generation > 0 {
            out.push((99 + generation, "worker process is shutting down".into()));
        }
        Some(out)
    }
}

struct T {
    ops: Ops<Fake>,
    dir: tempfile::TempDir,
}

fn setup() -> T {
    let dir = tempfile::tempdir().unwrap();
    let p = |s: &str| dir.path().join(s).display().to_string();
    // nothing a test does may reach the real web server directories
    let cfg = Config {
        home_base: dir.path().to_path_buf(),
        web: crate::web::WebConfig {
            home_base: dir.path().display().to_string(),
            nginx_vhosts: p("nginx/vhosts"),
            apache_vhosts: p("httpd/vhosts"),
            nginx_etc: p("nginx"),
            apache_etc: p("httpd"),
            cert_dir: p("httpd-cert"),
            panel_tls: p("tls"),
            traffic_log: p("traffic.log"),
            logrotate_dir: Some(p("logrotate")),
            log_dir: p("logs"),
            reload_delay_ms: 0,
            ..Default::default()
        },
        cron: crate::cron::CronConfig {
            spool: p("cron"),
            shell: "/usr/libexec/anvis/cron-shell".into(),
        },
        container: crate::container::ContainerConfig {
            io_device: "/dev/vda".into(),
            image: "anvis-runtime:1".into(),
            state_dir: p("accounts"),
            lxcfs: p("lxcfs"),
            host_cpuinfo: p("cpuinfo"),
            masked: vec![p("sys/dmi"), p("sys/none")],
            ..Default::default()
        },
        files: crate::files::FileConfig {
            spool: p("spool"),
            max_bytes: 1 << 20,
        },
        // CloudLinux's tools: absent unless a test puts them there
        lve: crate::lve::LveConfig {
            lvectl: p("sbin/lvectl"),
            cagefsctl: p("sbin/cagefsctl"),
            cagefs_root: p("cagefs"),
        },
        ftp: crate::ftp::FtpConfig {
            passwd: p("proftpd.passwd"),
            ..Default::default()
        },
        mail: crate::mail::MailConfig {
            exim_dir: p("exim"),
            dovecot_passwd: p("dovecot.passwd"),
            ..Default::default()
        },
        ..Config::default()
    };
    T {
        ops: Ops {
            cfg,
            sys: Fake::new(),
            web_state: Default::default(),
        },
        dir,
    }
}

impl T {
    fn call(&self, op: &str, a: Value) -> Result<Value, OpError> {
        self.ops.dispatch(op, a)
    }
    fn commands(&self) -> Vec<String> {
        self.ops.sys.st().commands.clone()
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

    // CageFS's userdel hook leaves the account's lock file behind
    std::fs::create_dir_all(t.dir.path().join("cagefs/45")).unwrap();
    std::fs::write(t.dir.path().join("cagefs/45/uxs1.lock"), "").unwrap();
    let r = t
        .call(
            "account.delete",
            json!({"name": "uxs1", "quota_mount": "/"}),
        )
        .unwrap();
    assert_eq!(r["deleted"], true);
    assert!(
        !t.dir.path().join("cagefs/45/uxs1.lock").exists(),
        "CageFS's lock left"
    );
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
            web_state: Default::default(),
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
            web_state: Default::default(),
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

// ---- web sites -------------------------------------------------------------------------

fn web_setup() -> T {
    let t = setup();
    let base = t.dir.path().to_path_buf();
    t.ops
        .sys
        .st()
        .users
        .insert("u1".into(), user("u1", 1001, 1001, "/x"));
    std::fs::create_dir_all(base.join("u1/data/logs")).unwrap();
    std::fs::create_dir_all(base.join("httpd-cert/u1")).unwrap();
    for ext in ["crtca", "crt", "key"] {
        std::fs::write(
            base.join(format!("httpd-cert/u1/example.uz_le1.{ext}")),
            "x",
        )
        .unwrap();
    }
    t
}

fn site_json() -> Value {
    json!({
        "account": "u1", "name": "example.uz", "aliases": ["www.example.uz"],
        "docroot": "www/example.uz", "ips": ["192.0.2.10"], "email": "webmaster@example.uz",
        "active": true, "backend": {"kind": "php", "version": "74", "handler": "lsapi"},
        "tls": {"cert": "example.uz_le1", "chain": false}, "https_redirect": true,
        "gzip_level": 5, "expires": "7d", "static_ext": ["jpg", "css"]
    })
}

impl T {
    fn read(&self, rel: &str) -> Option<String> {
        std::fs::read_to_string(self.dir.path().join(rel)).ok()
    }
    fn count(&self, prefix: &str) -> usize {
        self.ops
            .sys
            .st()
            .commands
            .iter()
            .filter(|c| c.starts_with(prefix))
            .count()
    }
}

#[test]
fn web_apply_writes_checks_and_reloads_once() {
    let t = web_setup();
    let r = t.call("web.apply", json!({ "site": site_json() })).unwrap();
    assert_eq!(r["changed"], true);
    let ngx = t.read("nginx/vhosts/u1/example.uz.conf").unwrap();
    assert!(ngx.contains("server_name example.uz www.example.uz ;"));
    // the chain file exists, so it is used whatever the request said
    assert!(ngx.contains("example.uz_le1.crtca\";"));
    assert!(
        t.read("httpd/vhosts/u1/example.uz.conf")
            .unwrap()
            .contains("SetHandler application/x-lsphp74")
    );
    assert!(
        t.dir.path().join("u1/data/www/example.uz").is_dir(),
        "document root created"
    );
    assert_eq!(
        t.count("/usr/sbin/runuser -u u1 -- /usr/bin/mkdir -p -- "),
        1
    );
    let page = t.read("u1/data/www/example.uz/index.html").unwrap();
    assert!(
        page.contains("<h1>example.uz</h1>"),
        "a new site has a first page"
    );
    assert_eq!(t.count("/usr/sbin/runuser -u u1 -- /usr/bin/tee -- "), 1);
    // an existing document root keeps what it holds
    std::fs::write(
        t.dir.path().join("u1/data/www/example.uz/index.html"),
        "mine",
    )
    .unwrap();
    t.call("web.apply", json!({ "site": site_json() })).unwrap();
    assert_eq!(t.read("u1/data/www/example.uz/index.html").unwrap(), "mine");
    assert_eq!(t.count("/usr/sbin/runuser -u u1 -- /usr/bin/tee -- "), 1);
    // log files: 0660, owned by the web user and the account's group, linked into data/logs
    assert_eq!(t.mode("logs/example.uz.access.log"), 0o660);
    assert_eq!(t.mode("logs"), 0o711);
    assert!(
        t.ops
            .sys
            .st()
            .chowns
            .iter()
            .any(|(p, u, g)| p.ends_with("logs/example.uz.error.log") && *u == 48 && *g == 1001)
    );
    assert!(
        t.dir
            .path()
            .join("u1/data/logs/example.uz.access.log")
            .exists()
    );
    // rotated daily by root, in place
    let lr = t.read("logrotate/example.uz").unwrap();
    let logs = t.dir.path().join("logs").display().to_string();
    assert!(lr.contains(&format!(
        "{logs}/example.uz.access.log {logs}/example.uz.error.log {{\n"
    )));
    assert!(lr.contains("\tcopytruncate\n") && lr.contains("\tmissingok\n"));
    assert!(!lr.contains("\tsu ") && !lr.contains("olddir"));
    assert_eq!(t.count("/usr/sbin/nginx -t -q"), 1);
    assert_eq!(t.count("/usr/sbin/httpd -t"), 1);
    assert_eq!(t.count("/usr/sbin/nginx -s reload"), 1);
    assert_eq!(t.count("/usr/sbin/httpd -k graceful"), 1);

    // the same site again: nothing to do, nothing reloaded
    let r = t.call("web.apply", json!({ "site": site_json() })).unwrap();
    assert_eq!(r["changed"], false);
    assert_eq!(t.count("/usr/sbin/nginx -s reload"), 1);
    // no temporary files left behind
    let names: Vec<_> = std::fs::read_dir(t.dir.path().join("nginx/vhosts/u1"))
        .unwrap()
        .map(|e| e.unwrap().file_name().into_string().unwrap())
        .collect();
    assert_eq!(names, ["example.uz.conf"]);
}

#[test]
fn web_apply_rolls_back_what_the_server_refuses() {
    let t = web_setup();
    t.call("web.apply", json!({ "site": site_json() })).unwrap();
    let before = t.read("nginx/vhosts/u1/example.uz.conf").unwrap();

    let mut changed = site_json();
    changed["active"] = json!(false);
    t.ops.sys.st().fail_next = Some("nginx".into());
    let e = t.call("web.apply", json!({ "site": changed })).unwrap_err();
    assert_eq!(e.code, Code::Failed);
    assert_eq!(
        t.read("nginx/vhosts/u1/example.uz.conf").unwrap(),
        before,
        "old file restored"
    );
    assert!(
        t.read("httpd/vhosts/u1/example.uz.conf")
            .unwrap()
            .contains("SetHandler")
    );
    assert_eq!(t.count("/usr/sbin/nginx -s reload"), 1, "nothing reloaded");

    // a new site that is refused leaves no file at all
    let mut other = site_json();
    other["name"] = json!("other.uz");
    other["aliases"] = json!([]);
    other["tls"] = Value::Null;
    other["https_redirect"] = json!(false);
    t.ops.sys.st().fail_next = Some("httpd".into());
    t.call("web.apply", json!({ "site": other })).unwrap_err();
    assert!(t.read("nginx/vhosts/u1/other.uz.conf").is_none());
    assert!(t.read("httpd/vhosts/u1/other.uz.conf").is_none());

    // the change applies once the configuration is accepted
    assert_eq!(
        t.call("web.apply", json!({ "site": changed })).unwrap()["changed"],
        true
    );
    assert!(
        t.read("nginx/vhosts/u1/example.uz.conf")
            .unwrap()
            .contains("/disabled/index.html")
    );
}

#[test]
fn web_apply_certificate_files() {
    let t = web_setup();
    let dir = t.dir.path().join("httpd-cert/u1");
    std::fs::remove_file(dir.join("example.uz_le1.crtca")).unwrap();
    t.call("web.apply", json!({ "site": site_json() })).unwrap();
    assert!(
        t.read("nginx/vhosts/u1/example.uz.conf")
            .unwrap()
            .contains("example.uz_le1.crt\";")
    );

    std::fs::remove_file(dir.join("example.uz_le1.key")).unwrap();
    assert_eq!(
        t.code("web.apply", json!({ "site": site_json() })),
        Code::NotFound
    );
    // a symlink is not a certificate file
    std::os::unix::fs::symlink("/etc/shadow", dir.join("example.uz_le1.key")).unwrap();
    assert_eq!(
        t.code("web.apply", json!({ "site": site_json() })),
        Code::NotFound
    );
}

#[test]
fn web_apply_owner_rules() {
    let t = web_setup();
    let mut s = site_json();
    s["account"] = json!("nobody2");
    assert_eq!(t.code("web.apply", json!({ "site": s })), Code::NotFound);
    s["account"] = json!("legacy"); // exists, but uid 1500 has no data directory here
    assert_eq!(t.code("web.apply", json!({ "site": s })), Code::NotFound);
    s["account"] = json!("apache");
    assert_eq!(t.code("web.apply", json!({ "site": s })), Code::Refused);
    s["account"] = json!("u1");
    s["docroot"] = json!("../../etc");
    assert_eq!(t.code("web.apply", json!({ "site": s })), Code::Invalid);
    assert_eq!(t.count("/usr/sbin/nginx"), 0, "nothing reached the servers");
}

#[test]
fn web_apply_switches_backends_and_cleans_up() {
    let t = web_setup();
    let legacy = t
        .dir
        .path()
        .join("nginx/vhosts-resources/example.uz/dynamic");
    std::fs::create_dir_all(&legacy).unwrap();
    std::fs::write(
        legacy.join("reqlimit.conf"),
        "limit_req zone=example.uz burst=100;",
    )
    .unwrap();
    t.call("web.apply", json!({ "site": site_json() })).unwrap();
    assert!(
        !legacy.join("reqlimit.conf").exists(),
        "previous panel's limit file removed"
    );

    let mut app = site_json();
    app["backend"] = json!({"kind": "app", "socket": 0});
    app["rate_limit"] = json!(25);
    t.call("web.apply", json!({ "site": app })).unwrap();
    assert!(
        t.read("httpd/vhosts/u1/example.uz.conf").is_none(),
        "no Apache host for an app"
    );
    assert!(
        t.read("nginx/vhosts/u1/example.uz.conf")
            .unwrap()
            .contains("python/0.sock")
    );
    assert!(
        t.read("nginx/conf.d/anvis-limits.conf")
            .unwrap()
            .contains("zone=anvis_r25")
    );
}

#[test]
fn web_remove() {
    let t = web_setup();
    t.call("web.apply", json!({ "site": site_json() })).unwrap();
    assert!(t.read("logs/example.uz.access.log").is_some());
    let r = t
        .call("web.remove", json!({"account": "u1", "name": "example.uz"}))
        .unwrap();
    assert_eq!(r["changed"], true);
    assert!(t.read("nginx/vhosts/u1/example.uz.conf").is_none());
    assert!(t.read("httpd/vhosts/u1/example.uz.conf").is_none());
    assert!(
        t.dir.path().join("u1/data/www/example.uz").is_dir(),
        "site files are kept"
    );
    assert!(
        t.read("logs/example.uz.access.log").is_none()
            && t.read("logs/example.uz.error.log").is_none(),
        "the node's logs go with the site"
    );
    assert!(
        t.read("logrotate/example.uz").is_none(),
        "and their rotation"
    );
    assert!(
        t.read("httpd-cert/u1/example.uz_le1.key").is_some(),
        "certificates are kept"
    );
    let r = t
        .call("web.remove", json!({"account": "u1", "name": "example.uz"}))
        .unwrap();
    assert_eq!(r["changed"], false);
    assert_eq!(
        t.code("web.remove", json!({"account": "u1", "name": "../x"})),
        Code::Invalid
    );
}

#[test]
fn web_node_without_apache() {
    let mut t = web_setup();
    t.ops.cfg.web.apache = None;
    assert_eq!(
        t.code("web.apply", json!({ "site": site_json() })),
        Code::Refused
    );
    let mut s = site_json();
    s["backend"] = json!({"kind": "static"});
    t.call("web.apply", json!({ "site": s })).unwrap();
    assert_eq!(t.count("/usr/sbin/httpd"), 0);
}

#[test]
fn web_changes_share_reloads() {
    let mut t = web_setup();
    t.ops.cfg.web.reload_delay_ms = 50;
    let t = std::sync::Arc::new(t);
    let threads: Vec<_> = (0..20)
        .map(|i| {
            let t = t.clone();
            std::thread::spawn(move || {
                let mut s = site_json();
                s["name"] = json!(format!("s{i}.example.uz"));
                s["aliases"] = json!([]);
                s["tls"] = Value::Null;
                s["https_redirect"] = json!(false);
                t.call("web.apply", json!({ "site": s })).unwrap();
            })
        })
        .collect();
    for th in threads {
        th.join().unwrap();
    }
    // how many share one reload depends on how fast the disk syncs each change; the
    // sharing itself is measured exactly by web_reloads_coalesce
    let reloads = t.count("/usr/sbin/nginx -s reload");
    assert!(
        (1..20).contains(&reloads),
        "{reloads} reloads for 20 changes"
    );
    assert_eq!(
        t.count("/usr/sbin/nginx -t"),
        20,
        "every change was checked"
    );
}

#[test]
fn web_reloads_coalesce() {
    let mut t = web_setup();
    t.ops.cfg.web.reload_delay_ms = 100;
    let t = std::sync::Arc::new(t);
    let start = std::sync::Arc::new(std::sync::Barrier::new(20));
    let threads: Vec<_> = (0..20)
        .map(|_| {
            let (t, start) = (t.clone(), start.clone());
            std::thread::spawn(move || {
                start.wait();
                t.ops.reload().unwrap();
            })
        })
        .collect();
    for th in threads {
        th.join().unwrap();
    }
    // the first caller's round may start before the others ask: at most one more
    let reloads = t.count("/usr/sbin/nginx -s reload");
    assert!(
        (1..=2).contains(&reloads),
        "{reloads} reloads for 20 requests"
    );
    assert_eq!(t.count("/usr/sbin/httpd -k graceful"), reloads);
}

#[test]
fn web_reload_waits_for_the_new_configuration() {
    let mut t = web_setup();
    t.ops.cfg.web.reload_wait_ms = 100;
    // a server that is not running is only signalled
    t.ops.sys.st().stopped.push("httpd".into());
    t.call("web.apply", json!({ "site": site_json() })).unwrap();
    t.ops.sys.st().stopped.clear();
    // a server that never picks up the change fails the operation, for a retry
    t.ops.sys.st().stuck.push("nginx".into());
    let mut s = site_json();
    s["active"] = json!(false);
    let e = t.call("web.apply", json!({ "site": s })).unwrap_err();
    assert!(
        e.message.contains("did not start new workers"),
        "{}",
        e.message
    );
}

#[test]
fn cert_selfsigned() {
    let t = web_setup();
    let args = json!({"account": "u1", "name": "new.uz", "names": ["new.uz", "www.new.uz"]});
    assert_eq!(
        t.call("cert.selfsigned", args.clone()).unwrap()["created"],
        true
    );
    assert_eq!(t.mode("httpd-cert/u1/new.uz.key"), 0o600);
    assert_eq!(t.mode("httpd-cert/u1/new.uz.crt"), 0o600);
    let cmd = t.ops.sys.st().commands.last().unwrap().clone();
    assert!(
        cmd.contains("-subj /CN=new.uz")
            && cmd.contains("subjectAltName=DNS:new.uz,DNS:www.new.uz"),
        "{cmd}"
    );
    // an existing certificate is kept
    assert_eq!(t.call("cert.selfsigned", args).unwrap()["created"], false);
    assert_eq!(t.count("/usr/bin/openssl"), 1);
    // nothing half-made when openssl fails
    t.ops.sys.st().fail_next = Some("openssl".into());
    let bad = json!({"account": "u1", "name": "b.uz", "names": ["b.uz"]});
    assert_eq!(t.code("cert.selfsigned", bad), Code::Failed);
    let left: Vec<_> = std::fs::read_dir(t.dir.path().join("httpd-cert/u1"))
        .unwrap()
        .map(|e| e.unwrap().file_name().into_string().unwrap())
        .filter(|n| n.starts_with("b.uz") || n.starts_with(".b.uz"))
        .collect();
    assert!(left.is_empty(), "{left:?}");
    for bad in [
        json!({"account": "u1", "name": "../x", "names": ["a.uz"]}),
        json!({"account": "u1", "name": "a.uz", "names": []}),
        json!({"account": "u1", "name": "a.uz", "names": ["a.uz -x"]}),
        json!({"account": "u1", "name": "a.uz", "names": ["a.uz"], "days": 0}),
    ] {
        assert_eq!(t.code("cert.selfsigned", bad), Code::Invalid);
    }
    assert_eq!(
        t.code(
            "cert.selfsigned",
            json!({"account": "root", "name": "a.uz", "names": ["a.uz"]})
        ),
        Code::Refused
    );
}

#[test]
fn account_delete_takes_certificates_and_waits_for_sites() {
    let t = web_setup();
    t.call("web.apply", json!({ "site": site_json() })).unwrap();
    let home = t.dir.path().join("u1/data");
    t.ops.sys.st().users.get_mut("u1").unwrap().home = home.display().to_string();
    assert_eq!(
        t.code("account.delete", json!({"name": "u1"})),
        Code::Refused,
        "an account with site configurations is not removed"
    );
    assert!(t.ops.sys.st().users.contains_key("u1"));
    t.call("web.remove", json!({"account": "u1", "name": "example.uz"}))
        .unwrap();
    assert_eq!(
        t.call("account.delete", json!({"name": "u1"})).unwrap()["deleted"],
        true
    );
    for gone in ["httpd-cert/u1", "nginx/vhosts/u1", "httpd/vhosts/u1"] {
        assert!(!t.dir.path().join(gone).exists(), "{gone} left");
    }
}

fn pem(label: &str, body: &str) -> String {
    format!("-----BEGIN {label}-----\n{body}\nQUJD\n-----END {label}-----\n")
}

#[test]
fn cert_install() {
    let t = web_setup();
    let (cert, chain, key) = (
        pem("CERTIFICATE", "pubA"),
        pem("CERTIFICATE", "pubI1") + &pem("CERTIFICATE", "pubI2"),
        pem("RSA PRIVATE KEY", "pubA"),
    );
    let args = |cert: &str, chain: &str, key: &str| json!({"account": "u1", "name": "example.uz_le3", "cert": cert, "chain": chain, "key": key});
    let r = t.call("cert.install", args(&cert, &chain, &key)).unwrap();
    assert_eq!(r["changed"], true);
    assert_eq!(t.read("httpd-cert/u1/example.uz_le3.crt").unwrap(), cert);
    assert_eq!(
        t.read("httpd-cert/u1/example.uz_le3.crtca").unwrap(),
        format!("{cert}{chain}")
    );
    assert_eq!(t.read("httpd-cert/u1/example.uz_le3.key").unwrap(), key);
    for ext in ["crt", "crtca", "key"] {
        assert_eq!(
            t.mode(&format!("httpd-cert/u1/example.uz_le3.{ext}")),
            0o600
        );
    }
    assert_eq!(t.count("/usr/sbin/nginx -s reload"), 1);
    // the same files again change nothing
    let r = t.call("cert.install", args(&cert, &chain, &key)).unwrap();
    assert_eq!(r["changed"], false);
    assert_eq!(t.count("/usr/sbin/nginx -s reload"), 1);
    // without a chain the .crtca goes
    t.call("cert.install", args(&cert, "", &key)).unwrap();
    assert!(t.read("httpd-cert/u1/example.uz_le3.crtca").is_none());

    let other_key = pem("RSA PRIVATE KEY", "pubB");
    for (a, why) in [
        (args(&cert, "", &other_key), "a key of another certificate"),
        (args(&cert, "", "not pem"), "a key that is not PEM"),
        (args(&(cert.clone() + &cert), "", &key), "two certificates"),
        (args(&cert, &key, &key), "a key in the chain"),
        (
            args(&(cert.clone() + "include /etc/x;\n"), "", &key),
            "text outside the blocks",
        ),
        (
            args(&pem("CERTIFICATE", "nopub"), "", &key),
            "an unreadable certificate",
        ),
        (
            json!({"account": "u1", "name": "../x", "cert": cert, "key": key}),
            "a path as name",
        ),
    ] {
        assert_eq!(t.code("cert.install", a), Code::Invalid, "{why}");
    }
    assert_eq!(
        t.read("httpd-cert/u1/example.uz_le3.key").unwrap(),
        key,
        "a refused install left the files alone"
    );
    assert_eq!(
        t.code(
            "cert.install",
            json!({"account": "root", "name": "x", "cert": cert, "key": key})
        ),
        Code::Refused
    );
}

#[test]
fn cert_delete() {
    let t = web_setup();
    // example.uz_le1 is on the site: refused
    let mut site = site_json();
    site["tls"] = json!({"cert": "example.uz_le1", "chain": true});
    t.call("web.apply", json!({ "site": site })).unwrap();
    assert_eq!(
        t.code(
            "cert.delete",
            json!({"account": "u1", "name": "example.uz_le1"})
        ),
        Code::Refused
    );
    assert!(t.read("httpd-cert/u1/example.uz_le1.key").is_some());
    // a name that is a prefix of the one in use is not "in use"
    std::fs::write(t.dir.path().join("httpd-cert/u1/example.uz_le.crt"), "x").unwrap();
    let r = t
        .call(
            "cert.delete",
            json!({"account": "u1", "name": "example.uz_le"}),
        )
        .unwrap();
    assert_eq!(r["deleted"], true);
    // off the site, it can go
    site["tls"] = Value::Null;
    site["https_redirect"] = json!(false);
    t.call("web.apply", json!({ "site": site })).unwrap();
    let r = t
        .call(
            "cert.delete",
            json!({"account": "u1", "name": "example.uz_le1"}),
        )
        .unwrap();
    assert_eq!(r["deleted"], true);
    for ext in ["crt", "crtca", "key"] {
        assert!(
            t.read(&format!("httpd-cert/u1/example.uz_le1.{ext}"))
                .is_none()
        );
    }
    let r = t
        .call(
            "cert.delete",
            json!({"account": "u1", "name": "example.uz_le1"}),
        )
        .unwrap();
    assert_eq!(r["deleted"], false);
    assert_eq!(
        t.code(
            "cert.delete",
            json!({"account": "u1", "name": "../../etc/x"})
        ),
        Code::Invalid
    );
}

// ---- mail ----------------------------------------------------------------------------

const CRAM: &str = "{CRAM-MD5}cd3ba7deaad6e5ca23448ba42e379747a9e0f7f1fbc00c8a81bbaac395731b56";

fn mail_setup() -> T {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    std::fs::create_dir_all(t.dir.path().join("exim/ssl")).unwrap();
    // a line the panel does not manage stays as it is
    std::fs::write(
        t.dir.path().join("exim/aliases"),
        "postmaster@other.uz:root:user\n",
    )
    .unwrap();
    t
}

fn read(t: &T, f: &str) -> String {
    std::fs::read_to_string(t.dir.path().join(f)).unwrap_or_default()
}

#[test]
fn mail_domain_and_mailbox_lines_match_the_previous_panel() {
    let t = mail_setup();
    t.call(
        "mail.domain.set",
        json!({"account": "u1", "name": "x.uz", "catchall": "/dev/null", "ip": "192.0.2.7"}),
    )
    .unwrap();
    assert_eq!(read(&t, "exim/domains"), "x.uz:x.uz:/dev/null:no\n");
    assert_eq!(read(&t, "exim/domainips"), "x.uz:192.0.2.7\n");
    let home = t
        .dir
        .path()
        .join("u1/data/email/x.uz/box")
        .display()
        .to_string();

    t.call(
        "mail.box.set",
        json!({"account": "u1", "address": "box@x.uz", "hash": CRAM, "quota_mb": 100}),
    )
    .unwrap();
    assert!(
        std::path::Path::new(&home).is_dir(),
        "mailbox directory made"
    );
    assert!(t.commands().iter().any(|c| c.contains(&format!(
        "runuser -u u1 -- /usr/bin/mkdir -p -m 0751 -- {home}"
    ))));
    assert_eq!(
        read(&t, "exim/passwd"),
        format!("box@x.uz:1001:1001:100:{home}:no\n")
    );
    assert_eq!(
        read(&t, "exim/aliases"),
        "postmaster@other.uz:root:user\nbox@x.uz:box@x.uz:user\n"
    );
    assert_eq!(
        read(&t, "dovecot.passwd"),
        format!(
            "box@x.uz:{CRAM}:1001:1001::{home}:::maildir:~/.maildir userdb_quota_rule=*:bytes=100M\n"
        )
    );

    // aliases and forwards, as the panel writes them
    t.call(
        "mail.box.set",
        json!({"account": "u1", "address": "box@x.uz", "hash": CRAM, "quota_mb": 0,
        "aliases": ["al1", "al2"], "forwards": ["ext@example.com", "x2@example.org"]}),
    )
    .unwrap();
    assert_eq!(
        read(&t, "exim/aliases"),
        "postmaster@other.uz:root:user\nbox@x.uz:box@x.uz,ext@example.com,x2@example.org:user\n\
         al1@x.uz:box@x.uz:fwd\nal2@x.uz:box@x.uz:fwd\n"
    );
    assert!(read(&t, "dovecot.passwd").ends_with(":bytes=0M\n"));
    // changing them replaces the old ones; without a kept copy only forwards remain
    t.call(
        "mail.box.set",
        json!({"account": "u1", "address": "box@x.uz", "hash": CRAM, "quota_mb": 0,
        "aliases": ["al3"], "forwards": ["ext@example.com"], "keep": false}),
    )
    .unwrap();
    assert_eq!(
        read(&t, "exim/aliases"),
        "postmaster@other.uz:root:user\nbox@x.uz:ext@example.com:user\nal3@x.uz:box@x.uz:fwd\n"
    );

    // suspended: exim refuses, Dovecot has no line
    t.call("mail.box.set", json!({"account": "u1", "address": "box@x.uz", "hash": CRAM, "quota_mb": 0, "suspended": true}))
        .unwrap();
    assert!(read(&t, "exim/passwd").ends_with(":yes\n"));
    assert_eq!(read(&t, "dovecot.passwd"), "");
    t.call(
        "mail.domain.set",
        json!({"account": "u1", "name": "x.uz", "catchall": "", "suspended": true}),
    )
    .unwrap();
    assert_eq!(read(&t, "exim/domains"), "x.uz:x.uz::yes\n");
    assert_eq!(read(&t, "exim/domainips"), "", "no ip: default interface");
}

#[test]
fn mail_refuses_what_does_not_fit() {
    let t = mail_setup();
    let bad_domain = |a: Value| t.call("mail.domain.set", a).unwrap_err().code;
    assert_eq!(
        bad_domain(json!({"account": "u1", "name": "X.uz", "catchall": ""})),
        Code::Invalid
    );
    assert_eq!(
        bad_domain(json!({"account": "u1", "name": "x.uz", "catchall": "/etc/passwd"})),
        Code::Invalid
    );
    assert_eq!(
        bad_domain(json!({"account": "u1", "name": "x.uz", "catchall": "", "ip": "1.2.3"})),
        Code::Invalid
    );
    assert_eq!(
        bad_domain(json!({"account": "root", "name": "x.uz", "catchall": ""})),
        Code::Refused
    );
    assert_eq!(
        bad_domain(json!({"account": "u1", "name": "x.uz\nevil", "catchall": ""})),
        Code::Invalid
    );

    let b = |extra: Value| {
        let mut a = json!({"account": "u1", "address": "box@x.uz", "hash": CRAM, "quota_mb": 0});
        a.as_object_mut()
            .unwrap()
            .extend(extra.as_object().unwrap().clone());
        t.call("mail.box.set", a).map(|_| ()).map_err(|e| e.code)
    };
    assert_eq!(b(json!({})), Err(Code::NotFound), "no such mail domain");
    t.call(
        "mail.domain.set",
        json!({"account": "u1", "name": "x.uz", "catchall": ""}),
    )
    .unwrap();
    assert_eq!(b(json!({"address": "Box@x.uz"})), Err(Code::Invalid));
    assert_eq!(b(json!({"address": "a..b@x.uz"})), Err(Code::Invalid));
    assert_eq!(b(json!({"hash": "plain"})), Err(Code::Invalid));
    assert_eq!(b(json!({"hash": "{X}a:b"})), Err(Code::Invalid));
    assert_eq!(
        b(json!({"forwards": ["not an address"]})),
        Err(Code::Invalid)
    );
    assert_eq!(b(json!({"aliases": ["box"]})), Err(Code::Invalid), "itself");
    assert_eq!(b(json!({"aliases": ["a b"]})), Err(Code::Invalid));
    assert_eq!(b(json!({"surprise": 1})), Err(Code::Invalid));
    // an alias cannot take another mailbox's or alias's address
    assert_eq!(
        b(json!({"address": "other@x.uz", "aliases": ["sales"]})),
        Ok(())
    );
    assert_eq!(b(json!({"aliases": ["other"]})), Err(Code::Refused));
    assert_eq!(b(json!({"aliases": ["sales"]})), Err(Code::Refused));
    assert_eq!(b(json!({"aliases": ["info"]})), Ok(()));
    assert_eq!(
        b(json!({"aliases": ["info", "help"]})),
        Ok(()),
        "its own alias again"
    );
}

#[test]
fn mail_removal_takes_lines_keys_and_mail() {
    let t = mail_setup();
    t.call(
        "mail.domain.set",
        json!({"account": "u1", "name": "x.uz", "catchall": "/dev/null", "ip": "192.0.2.7"}),
    )
    .unwrap();
    t.call(
        "mail.domain.set",
        json!({"account": "u1", "name": "y.uz", "catchall": "/dev/null"}),
    )
    .unwrap();
    for a in ["a@x.uz", "b@x.uz", "c@y.uz"] {
        t.call(
            "mail.box.set",
            json!({"account": "u1", "address": a, "hash": CRAM, "quota_mb": 0, "aliases": ["al"]}),
        )
        .ok();
    }
    t.call("mail.box.set", json!({"account": "u1", "address": "b@x.uz", "hash": CRAM, "quota_mb": 0, "aliases": ["bb"]})).unwrap();
    std::fs::write(t.dir.path().join("exim/ssl/x.uz.private"), "KEY").unwrap();
    std::fs::write(t.dir.path().join("exim/ssl/x.uz.txt"), "TXT").unwrap();

    t.call(
        "mail.box.remove",
        json!({"account": "u1", "address": "b@x.uz"}),
    )
    .unwrap();
    assert!(!read(&t, "exim/passwd").contains("b@x.uz"));
    assert!(
        !read(&t, "exim/aliases").contains("b@x.uz"),
        "its aliases too"
    );
    assert!(read(&t, "exim/aliases").contains("al@x.uz:a@x.uz:fwd"));
    assert!(!t.dir.path().join("u1/data/email/x.uz/b").exists());

    t.call(
        "mail.domain.remove",
        json!({"account": "u1", "name": "x.uz"}),
    )
    .unwrap();
    for f in [
        "exim/domains",
        "exim/domainips",
        "exim/passwd",
        "exim/aliases",
        "dovecot.passwd",
    ] {
        assert!(!read(&t, f).contains("x.uz"), "{f}");
    }
    assert!(
        read(&t, "exim/passwd").contains("c@y.uz"),
        "other domain kept"
    );
    assert!(read(&t, "exim/aliases").contains("postmaster@other.uz"));
    assert!(!t.dir.path().join("exim/ssl/x.uz.private").exists());
    assert!(!t.dir.path().join("u1/data/email/x.uz").exists());
    // removing again is fine
    t.call(
        "mail.domain.remove",
        json!({"account": "u1", "name": "x.uz"}),
    )
    .unwrap();
    t.call(
        "mail.box.remove",
        json!({"account": "u1", "address": "b@x.uz"}),
    )
    .unwrap();
}

#[test]
fn dkim_key_is_made_once_and_described_like_the_previous_panel() {
    let t = mail_setup();
    let r = t.call("mail.dkim", json!({"name": "x.uz"})).unwrap();
    assert_eq!(r["selector"], "dkim");
    assert_eq!(r["txt"], "v=DKIM1; k=rsa; s=email; p=pub:FAKEKEY");
    assert_eq!(t.mode("exim/ssl/x.uz.private"), 0o600);
    assert!(read(&t, "exim/ssl/x.uz.txt").starts_with("dkim._domainkey\tIN\tTXT\t( \"v=DKIM1; k=rsa; s=email; \"\n\t  \"p=pub:FAKEKEY\" )  ; ----- DKIM key dkim for x.uz\n"));
    // an existing key is kept: the published record stays valid
    std::fs::write(t.dir.path().join("exim/ssl/x.uz.private"), "pub:OLDKEY\n").unwrap();
    let r = t
        .call("mail.dkim", json!({"name": "x.uz", "bits": 4096}))
        .unwrap();
    assert_eq!(r["txt"], "v=DKIM1; k=rsa; s=email; p=pub:OLDKEY");
    assert_eq!(
        t.commands()
            .iter()
            .filter(|c| c.contains("genpkey"))
            .count(),
        1
    );
    assert_eq!(
        t.code("mail.dkim", json!({"name": "x.uz", "bits": 512})),
        Code::Invalid
    );
    assert_eq!(t.code("mail.dkim", json!({"name": "../x"})), Code::Invalid);
}

#[test]
fn dkim_txt_file_matches_the_previous_panel_layout() {
    let b64 = "A".repeat(392); // a 2048-bit key
    let f = crate::mail::dkim_txt_file("x.uz", &b64);
    let chunks: Vec<usize> = f.split('"').skip(1).step_by(2).map(str::len).collect();
    assert_eq!(chunks, [25, 252, 142]);
    assert!(f.ends_with("\" )  ; ----- DKIM key dkim for x.uz\n"));
    assert_eq!(f.lines().count(), 3);
}

// ---- FTP -----------------------------------------------------------------------------

const CRYPT: &str = "$6$abcdefgh12345678$iPLcTpgl8YofRbmz6jK/iCTAv/JkRqPJIM5iHOikJPdAqIbBGLvr98AlYe3bATn6Iwh11X9AKNc8ZneZxcVqq0";

#[test]
fn ftp_user_lines_match_the_previous_panel() {
    let t = mail_setup();
    let data = t.dir.path().join("u1/data").display().to_string();
    t.call(
        "ftp.user.set",
        json!({"account": "u1", "name": "ft1", "hash": CRYPT, "home": "/www"}),
    )
    .unwrap();
    assert_eq!(
        read(&t, "proftpd.passwd"),
        format!("ft1:{CRYPT}:1001:1001::{data}/www:/bin/false\n")
    );
    assert_eq!(t.mode("proftpd.passwd"), 0o640);
    assert!(
        t.dir.path().join("u1/data/www").is_dir(),
        "home made as the account"
    );
    t.call(
        "ftp.user.set",
        json!({"account": "u1", "name": "ft2", "hash": CRYPT, "home": "/"}),
    )
    .unwrap();
    assert!(
        read(&t, "proftpd.passwd").contains(&format!("ft2:{CRYPT}:1001:1001::{data}:/bin/false\n"))
    );
    // suspended: no line; resumed: back
    t.call(
        "ftp.user.set",
        json!({"account": "u1", "name": "ft1", "hash": CRYPT, "home": "/www", "suspended": true}),
    )
    .unwrap();
    assert!(!read(&t, "proftpd.passwd").contains("ft1:"));
    t.call(
        "ftp.user.set",
        json!({"account": "u1", "name": "ft1", "hash": CRYPT, "home": "/www"}),
    )
    .unwrap();
    t.call("ftp.user.remove", json!({"account": "u1", "name": "ft1"}))
        .unwrap();
    assert!(!read(&t, "proftpd.passwd").contains("ft1:"));
    assert!(read(&t, "proftpd.passwd").contains("ft2:"));
}

#[test]
fn ftp_refuses_other_accounts_users_and_bad_values() {
    let t = mail_setup();
    t.call("account.ensure", json!({"name": "u2"})).unwrap();
    t.call(
        "ftp.user.set",
        json!({"account": "u1", "name": "ft1", "hash": CRYPT, "home": "/"}),
    )
    .unwrap();
    let set = |acct: &str, name: &str, hash: &str, home: &str| {
        t.call(
            "ftp.user.set",
            json!({"account": acct, "name": name, "hash": hash, "home": home}),
        )
        .map(|_| ())
        .map_err(|e| e.code)
    };
    assert_eq!(
        set("u2", "ft1", CRYPT, "/"),
        Err(Code::Refused),
        "another account's user"
    );
    // removing as another account leaves it alone
    t.call("ftp.user.remove", json!({"account": "u2", "name": "ft1"}))
        .unwrap();
    assert!(read(&t, "proftpd.passwd").contains("ft1:"));
    assert_eq!(set("u1", "Ft1", CRYPT, "/"), Err(Code::Invalid));
    assert_eq!(set("u1", "x", CRYPT, "/"), Err(Code::Invalid));
    assert_eq!(set("u1", "ft3", "plain", "/"), Err(Code::Invalid));
    assert_eq!(set("u1", "ft3", "$6$a:b", "/"), Err(Code::Invalid));
    assert_eq!(set("u1", "ft3", CRYPT, "/../u2"), Err(Code::Invalid));
    assert_eq!(set("u1", "ft3", CRYPT, "/www/../../u2"), Err(Code::Invalid));
    assert_eq!(set("u1", "ft3", CRYPT, "/www:x"), Err(Code::Invalid));
    assert_eq!(set("root", "ft3", CRYPT, "/"), Err(Code::Refused));
    assert_eq!(set("u1", "ft3", CRYPT, "./www/./a"), Ok(()));
    assert!(read(&t, "proftpd.passwd").contains("/u1/data/www/a:/bin/false"));
}

// ---- MySQL ---------------------------------------------------------------------------

const NATIVE: &str = "*2470C0C06DEE42FD1618BB99005ADCA2EC9D1E19";

impl T {
    fn sql(&self) -> Vec<String> {
        std::mem::take(&mut self.ops.sys.st().sql)
    }
    fn sql_reply(&self, part: &str, rows: &str) {
        self.ops
            .sys
            .st()
            .sql_replies
            .push((part.into(), rows.into()));
    }
}

#[test]
fn databases_and_users_as_the_previous_panel_made_them() {
    let t = mail_setup();
    t.call("db.create", json!({"account": "u1", "name": "u1_shop"}))
        .unwrap();
    assert_eq!(
        t.sql(),
        [
            "SHOW DATABASES LIKE 'u1\\_shop';",
            "CREATE DATABASE `u1_shop` CHARACTER SET utf8mb4;"
        ]
    );
    t.call(
        "db.user.set",
        json!({"account": "u1", "name": "u1_shop", "hash": NATIVE, "grant": ["u1_shop"]}),
    )
    .unwrap();
    let sql = t.sql();
    assert_eq!(
        sql[1],
        format!(
            "CREATE USER 'u1_shop'@'localhost' IDENTIFIED WITH mysql_native_password AS '{NATIVE}';\n\
         GRANT ALL PRIVILEGES ON `u1\\_shop`.* TO 'u1_shop'@'localhost' WITH GRANT OPTION;\n"
        )
    );
    // an existing (suspended) user: password changed where it is
    t.sql_reply("SELECT host FROM mysql.user", "dsbl_localhost\n");
    t.call(
        "db.user.set",
        json!({"account": "u1", "name": "u1_shop", "hash": NATIVE}),
    )
    .unwrap();
    assert_eq!(
        t.sql()[1],
        format!(
            "ALTER USER 'u1_shop'@'dsbl_localhost' IDENTIFIED WITH mysql_native_password AS '{NATIVE}';\n"
        )
    );
    t.call("db.user.drop", json!({"account": "u1", "name": "u1_shop"}))
        .unwrap();
    assert_eq!(
        t.sql(),
        ["DROP USER IF EXISTS 'u1_shop'@'localhost', 'u1_shop'@'dsbl_localhost';"]
    );
}

#[test]
fn dropping_a_database_takes_back_its_grants() {
    let t = mail_setup();
    t.sql_reply(
        "FROM mysql.db",
        "u1_a\tlocalhost\nu1_b\tdsbl_localhost\nroot\tlocalhost\n",
    );
    t.call("db.drop", json!({"account": "u1", "name": "u1_shop"}))
        .unwrap();
    let sql = t.sql();
    assert_eq!(
        sql[0],
        "SELECT user, host FROM mysql.db WHERE db = 'u1\\\\_shop';"
    );
    assert!(sql[1].contains("NOT LIKE 'u1\\_%'"), "{}", sql[1]);
    assert_eq!(
        sql[2],
        "DROP DATABASE IF EXISTS `u1_shop`;\n\
        REVOKE ALL PRIVILEGES ON `u1\\_shop`.* FROM 'u1_a'@'localhost';\n\
        REVOKE GRANT OPTION ON `u1\\_shop`.* FROM 'u1_a'@'localhost';\n\
        REVOKE ALL PRIVILEGES ON `u1\\_shop`.* FROM 'u1_b'@'dsbl_localhost';\n\
        REVOKE GRANT OPTION ON `u1\\_shop`.* FROM 'u1_b'@'dsbl_localhost';\n"
    );
}

#[test]
fn suspending_moves_users_and_ends_connections() {
    let t = mail_setup();
    t.sql_reply(
        "FROM mysql.user WHERE user LIKE",
        "u1_a\tlocalhost\nu1_b\tlocalhost\nu1_c\tdsbl_localhost\n",
    );
    t.sql_reply(
        "information_schema.processlist",
        "17\tu1_a\n18\tu1_b\nx\tu1_b\n",
    );
    let r = t
        .call("db.suspend", json!({"account": "u1", "suspended": true}))
        .unwrap();
    assert_eq!(r["users"], json!(["u1_a", "u1_b"]));
    assert_eq!(r["killed"], 2);
    let sql = t.sql();
    assert!(sql.contains(&"RENAME USER 'u1_a'@'localhost' TO 'u1_a'@'dsbl_localhost', 'u1_b'@'localhost' TO 'u1_b'@'dsbl_localhost';".to_string()));
    assert!(
        sql.contains(&"KILL CONNECTION 17;".to_string())
            && sql.contains(&"KILL CONNECTION 18;".to_string())
    );
    let r = t
        .call("db.suspend", json!({"account": "u1", "suspended": false}))
        .unwrap();
    assert_eq!(r["users"], json!(["u1_c"]));
    assert!(
        t.sql()
            .contains(&"RENAME USER 'u1_c'@'dsbl_localhost' TO 'u1_c'@'localhost';".to_string())
    );

    let r = t.call("db.release", json!({"account": "u1"})).unwrap();
    assert_eq!(r["killed"], 2);
    assert_eq!(r["mysql_users"], json!(["u1_a", "u1_b", "u1_c"]));
}

#[test]
fn database_names_stay_inside_the_account() {
    let t = mail_setup();
    t.call("account.ensure", json!({"name": "u2"})).unwrap();
    let c = |op: &str, a: Value| t.call(op, a).map(|_| ()).map_err(|e| e.code);
    for name in [
        "mysql", "u2_x", "u1_", "u1", "u1_X", "u1_a-b", "u1_a`b", "u1_a'b", "u1_%",
    ] {
        assert_eq!(
            c("db.create", json!({"account": "u1", "name": name})),
            Err(Code::Invalid),
            "{name}"
        );
        assert_eq!(
            c("db.drop", json!({"account": "u1", "name": name})),
            Err(Code::Invalid),
            "{name}"
        );
        // a plain name that is no user at all is simply not found (legacy users)
        let want = if ["mysql", "u2_x", "u1", "u1_"].contains(&name) {
            Code::NotFound
        } else {
            Code::Invalid
        };
        assert_eq!(
            c("db.user.drop", json!({"account": "u1", "name": name})),
            Err(want),
            "{name}"
        );
    }
    assert_eq!(
        c(
            "db.create",
            json!({"account": "u1", "name": format!("u1_{}", "a".repeat(62))})
        ),
        Err(Code::Invalid)
    );
    assert_eq!(
        c(
            "db.user.set",
            json!({"account": "u1", "name": format!("u1_{}", "a".repeat(30)), "hash": NATIVE})
        ),
        Err(Code::Invalid)
    );
    assert_eq!(
        c(
            "db.user.set",
            json!({"account": "u1", "name": "u1_a", "hash": NATIVE, "grant": ["u2_x"]})
        ),
        Err(Code::Invalid)
    );
    assert_eq!(
        c(
            "db.user.set",
            json!({"account": "u1", "name": "u1_a", "hash": "*abc"})
        ),
        Err(Code::Invalid)
    );
    assert_eq!(
        c("db.user.set", json!({"account": "u1", "name": "u1_a"})),
        Err(Code::Invalid),
        "new user needs a hash"
    );
    assert_eq!(
        c(
            "db.create",
            json!({"account": "u1", "name": "u1_a", "charset": "utf8mb4; DROP"})
        ),
        Err(Code::Invalid)
    );
    assert_eq!(
        c("db.create", json!({"account": "root", "name": "root_a"})),
        Err(Code::Refused)
    );
    t.sql_reply("SHOW DATABASES LIKE", "u1_a\n");
    assert_eq!(
        c("db.create", json!({"account": "u1", "name": "u1_a"})),
        Err(Code::Exists)
    );
    // rows the server returns for other accounts are never acted on
    t.sql_reply("information_schema.processlist", "17\tu2_a\n18\tu1x_b\n");
    t.sql_reply("FROM mysql.user WHERE user LIKE", "u2_a\tlocalhost\n");
    let r = t
        .call("db.suspend", json!({"account": "u1", "suspended": true}))
        .unwrap();
    assert_eq!(r, json!({"users": [], "killed": 0}));
}

#[test]
fn legacy_users_without_the_prefix_follow_their_account() {
    let t = mail_setup();
    t.call("account.ensure", json!({"name": "u2"})).unwrap();
    // bob: only on u1's databases; eve: also on u2's; adm: a global privilege
    t.sql_reply(
        "d.user NOT LIKE",
        "bob\tlocalhost\tu1\\_shop\tlocal\n\
         eve\tlocalhost\tu1\\_shop\tlocal\neve\tlocalhost\tu2\\_x\tlocal\n\
         adm\tlocalhost\tu1\\_shop\tglobal\n",
    );
    t.sql_reply(
        "SELECT host FROM mysql.user WHERE user = 'bob'",
        "localhost\n",
    );
    t.sql_reply(
        "SELECT host FROM mysql.user WHERE user = 'eve'",
        "localhost\n",
    );
    t.sql_reply("information_schema.processlist", "7\tbob\n8\teve\n");

    let r = t
        .call("db.suspend", json!({"account": "u1", "suspended": true}))
        .unwrap();
    assert_eq!(r["users"], json!(["bob"]));
    assert_eq!(r["killed"], 1);
    let sql = t.sql();
    assert!(sql.contains(&"RENAME USER 'bob'@'localhost' TO 'bob'@'dsbl_localhost';".to_string()));
    assert!(
        sql.iter()
            .any(|q| q.contains("user = 'bob'") && q.contains("processlist"))
    );
    assert!(!sql.contains(&"KILL CONNECTION 8;".to_string()));

    // the password of its own legacy user changes; another's or a global one's does not
    let hash = format!("*{}", "A".repeat(40));
    t.call(
        "db.user.set",
        json!({"account": "u1", "name": "bob", "hash": hash}),
    )
    .unwrap();
    for name in ["eve", "adm"] {
        assert_eq!(
            t.call(
                "db.user.set",
                json!({"account": "u1", "name": name, "hash": hash})
            )
            .map(|_| ())
            .map_err(|e| e.code),
            Err(Code::Invalid),
            "{name}"
        );
    }
    // and none is ever made: a new user must carry the prefix
    assert_eq!(
        t.call(
            "db.user.set",
            json!({"account": "u1", "name": "carol", "hash": hash})
        )
        .map(|_| ())
        .map_err(|e| e.code),
        Err(Code::Invalid)
    );
    // the database's last legacy user goes with it
    t.sql();
    t.sql_reply("FROM mysql.db WHERE db =", "bob\tlocalhost\n");
    t.sql_reply("SELECT COUNT(*) FROM mysql.db WHERE user = 'bob'", "0\n");
    t.call("db.drop", json!({"account": "u1", "name": "u1_shop"}))
        .unwrap();
    assert!(
        t.sql()
            .iter()
            .any(|q| q.contains("DROP USER IF EXISTS 'bob'@'localhost';"))
    );
}

#[test]
fn phpmyadmin_session_users_hold_one_database_and_expire() {
    let t = mail_setup();
    t.call("account.ensure", json!({"name": "u2"})).unwrap();
    let hash = format!("*{}", "B".repeat(40));
    t.sql_reply("SHOW DATABASES LIKE 'u1\\_shop'", "u1_shop\n");
    let open = |name: &str, db: &str| {
        t.call(
            "db.session.open",
            json!({"account": "u1", "name": name, "hash": hash, "db": db}),
        )
        .map(|_| ())
        .map_err(|e| e.code)
    };
    open("u1_S65A0B1C2D3E4", "u1_shop").unwrap();
    let sql = t.sql();
    assert_eq!(
        sql.last().unwrap(),
        &format!(
            "CREATE USER 'u1_S65A0B1C2D3E4'@'localhost' IDENTIFIED WITH mysql_native_password AS '{hash}';\n\
             GRANT ALL PRIVILEGES ON `u1\\_shop`.* TO 'u1_S65A0B1C2D3E4'@'localhost';"
        )
    );
    // names a customer could have, another account's, another database, a missing one
    for (name, db, want) in [
        ("u1_s65a0b1c2d3e4", "u1_shop", Code::Invalid),
        ("u1_S65A0B1C2D3E", "u1_shop", Code::Invalid),
        ("u2_S65A0B1C2D3E4", "u1_shop", Code::Invalid),
        ("u1_S65A0B1C2D3E4", "u2_x", Code::Invalid),
        ("u1_S65A0B1C2D3E4", "u1_none", Code::NotFound),
    ] {
        assert_eq!(open(name, db), Err(want), "{name} {db}");
    }
    assert_eq!(
        super::db::session_expiry("u1", "u1_S65A0B1C2D3E4"),
        Some(0x65A0B1C2)
    );

    // the sweep drops what expired, of any account, and nothing else
    t.sql();
    t.sql_reply(
        "BINARY user LIKE BINARY '%\\_S%'",
        "u1_S00000010AAAA\tlocalhost\nu2_S00000030BBBB\tlocalhost\nu1_shop\tlocalhost\nx_Sxx\tlocalhost\n",
    );
    t.sql_reply("processlist WHERE user IN", "41\tu1_S00000010AAAA\n");
    let r = t.call("db.session.sweep", json!({"before": 0x20})).unwrap();
    assert_eq!(r["dropped"], json!(["u1_S00000010AAAA"]));
    let sql = t.sql();
    assert!(sql.contains(&"KILL CONNECTION 41;".to_string()));
    assert_eq!(
        sql.last().unwrap(),
        "DROP USER IF EXISTS 'u1_S00000010AAAA'@'localhost';\n"
    );

    // suspending the account ends its sessions whatever their expiry
    t.sql_reply(
        "BINARY user LIKE BINARY 'u1\\_S%'",
        "u1_SFFFFFFFF0000\tlocalhost\n",
    );
    t.call("db.suspend", json!({"account": "u1", "suspended": true}))
        .unwrap();
    assert!(
        t.sql()
            .contains(&"DROP USER IF EXISTS 'u1_SFFFFFFFF0000'@'localhost';\n".to_string())
    );
    // and dropping the database ends a session on it
    t.sql_reply("FROM mysql.db WHERE db =", "u1_SFFFFFFFF0000\tlocalhost\n");
    t.call("db.drop", json!({"account": "u1", "name": "u1_shop"}))
        .unwrap();
    assert!(
        t.sql()
            .iter()
            .any(|q| q.contains("DROP USER IF EXISTS 'u1_SFFFFFFFF0000'@'localhost';"))
    );
}

// ---- cron ----------------------------------------------------------------------------

fn cron_setup() -> T {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    t
}

#[test]
fn crontab_in_the_previous_panels_layout() {
    let t = cron_setup();
    let r = t
        .call(
            "cron.set",
            json!({"account": "u1", "jobs": [
                {"schedule": "*/5  *  * * *", "command": "php /var/www/u1/data/www/x.uz/cron.php", "description": "site jobs"},
                {"schedule": "0 3 * * mon-fri", "command": "  /usr/bin/true  ", "active": false},
                {"schedule": "@daily", "command": "echo 50% > /dev/null"}
            ]}),
        )
        .unwrap();
    assert_eq!(r, json!({"jobs": 3, "active": 2}));
    assert_eq!(
        read(&t, "cron/u1"),
        "# Written by AnvisPanel: changes made here are replaced.\nMAILTO=\"\"\n\
         ## site jobs\n*/5 * * * *\tphp /var/www/u1/data/www/x.uz/cron.php\n\
         #0 3 * * mon-fri\t/usr/bin/true\n\
         @daily\techo 50% > /dev/null\n"
    );
    assert_eq!(t.mode("cron/u1"), 0o600);
    assert_eq!(t.mode("cron"), 0o700, "the spool made as cronie makes it");
    // suspended: every job commented out, kept
    let r = t
        .call(
            "cron.set",
            json!({"account": "u1", "suspended": true, "jobs": [
                {"schedule": "*/5 * * * *", "command": "a"}, {"schedule": "@hourly", "command": "b"}
            ]}),
        )
        .unwrap();
    assert_eq!(r["active"], 0);
    assert!(read(&t, "cron/u1").ends_with("#*/5 * * * *\ta\n#@hourly\tb\n"));
    // no jobs: the header only
    t.call("cron.set", json!({"account": "u1", "jobs": []}))
        .unwrap();
    assert_eq!(read(&t, "cron/u1").lines().count(), 2);
    t.call("cron.remove", json!({"account": "u1"})).unwrap();
    assert!(!t.dir.path().join("cron/u1").exists());
    // twice is the same as once; an account that is gone is fine
    t.call("cron.remove", json!({"account": "u1"})).unwrap();
    t.call("cron.remove", json!({"account": "gone"})).unwrap();
}

#[test]
fn a_moved_accounts_jobs_run_in_its_container() {
    let t = cron_setup();
    let jobs = json!([{"schedule": "* * * * *", "command": "SHELL=/bin/bash php x.php"}]);
    t.call(
        "cron.set",
        json!({"account": "u1", "jobs": jobs, "container": true}),
    )
    .unwrap();
    // SHELL is the cron shell, and a job's own text cannot change it: it is after its schedule
    assert_eq!(
        read(&t, "cron/u1"),
        "# Written by AnvisPanel: changes made here are replaced.\nMAILTO=\"\"\n\
         SHELL=/usr/libexec/anvis/cron-shell\n\
         * * * * *\tSHELL=/bin/bash php x.php\n"
    );
    // back on the node: cronie's own shell
    t.call("cron.set", json!({"account": "u1", "jobs": jobs}))
        .unwrap();
    assert!(!read(&t, "cron/u1").contains("SHELL=/usr"));
}

#[test]
fn cron_jobs_through_the_gate_are_counted_apart_from_ssh() {
    use crate::ssh::{MAX_CRON_JOBS, MAX_SESSIONS, Slot, parse_hello};
    let h = parse_hello(br#"{"tty":false,"command":"php x.php","cron":true}"#).unwrap();
    assert!(h.cron && h.command.as_deref() == Some("php x.php"));
    assert!(!parse_hello(br#"{"command":"ls"}"#).unwrap().cron);
    let ssh: Vec<_> = (0..MAX_SESSIONS)
        .map(|_| Slot::take(434343).unwrap())
        .collect();
    assert!(Slot::take(434343).is_none());
    // SSH sessions all taken: cron jobs still run, up to their own number
    let cron: Vec<_> = (0..MAX_CRON_JOBS)
        .map(|_| Slot::take_kind(434343, true).unwrap())
        .collect();
    assert!(Slot::take_kind(434343, true).is_none());
    drop(ssh);
    assert!(Slot::take(434343).is_some());
    drop(cron);
    assert!(Slot::take_kind(434343, true).is_some());
}

#[test]
fn cron_schedules_cronie_accepts() {
    use crate::cron::schedule;
    for ok in [
        "* * * * *",
        "0 0 1 1 0",
        "59 23 31 12 7",
        "*/15 0-6,22-23 */2 jan-mar SUN",
        "1-5/2 * * * *",
        "1,2,3 4 5 6 sat",
        "@reboot",
        "@hourly",
    ] {
        assert!(schedule(ok).is_some(), "{ok}");
    }
    for bad in [
        "",
        "* * * *",
        "* * * * * *",
        "60 * * * *",
        "* 24 * * *",
        "* * 0 * *",
        "* * 32 * *",
        "* * * 13 *",
        "* * * * 8",
        "5-1 * * * *",
        "*/0 * * * *",
        "*/ * * * *",
        "a * * * *",
        "* * * * mon,",
        "-1 * * * *",
        "* * * jan- *",
        "@every",
        "@daily extra",
        "* * * * * ;rm",
        "1;2 * * * *",
        "*/100 * * * *",
        "001 * * * *",
        "5/10 * * * *",
        "* * * * */0",
        "1-5/0 * * * *",
    ] {
        assert!(schedule(bad).is_none(), "{bad:?}");
    }
    assert_eq!(schedule(" 1  2 3 4 5 ").as_deref(), Some("1 2 3 4 5"));
}

#[test]
fn cron_refuses_bad_jobs_and_other_files() {
    let t = cron_setup();
    let set = |acct: &str, job: Value| {
        t.call("cron.set", json!({"account": acct, "jobs": [job]}))
            .map(|_| ())
            .map_err(|e| e.code)
    };
    let job = |s: &str, c: &str| json!({"schedule": s, "command": c});
    assert_eq!(set("u1", job("61 * * * *", "x")), Err(Code::Invalid));
    assert_eq!(set("u1", job("* * * * *", "")), Err(Code::Invalid));
    assert_eq!(set("u1", job("* * * * *", "   ")), Err(Code::Invalid));
    assert_eq!(
        set("u1", job("* * * * *", "a\n* * * * * root-job")),
        Err(Code::Invalid),
        "a second line"
    );
    assert_eq!(set("u1", job("* * * * *", "a\rb")), Err(Code::Invalid));
    assert_eq!(set("u1", job("* * * * *", "a\0b")), Err(Code::Invalid));
    assert_eq!(
        set("u1", job("* * * * *", &"x".repeat(4097))),
        Err(Code::Invalid)
    );
    assert_eq!(
        set(
            "u1",
            json!({"schedule": "* * * * *", "command": "x", "description": "a\nMAILTO=x"})
        ),
        Err(Code::Invalid)
    );
    assert_eq!(
        set(
            "u1",
            json!({"schedule": "* * * * *", "command": "x", "user": "root"})
        ),
        Err(Code::Invalid),
        "unknown fields"
    );
    assert_eq!(set("root", job("* * * * *", "x")), Err(Code::Refused));
    assert_eq!(
        set("legacy", job("* * * * *", "x")),
        Err(Code::Exists),
        "a system user that is not a panel account"
    );
    assert_eq!(set("nobody2", job("* * * * *", "x")), Err(Code::NotFound));
    assert_eq!(set("../u1", job("* * * * *", "x")), Err(Code::Invalid));
    let many: Vec<Value> = (0..501).map(|_| job("* * * * *", "x")).collect();
    assert_eq!(
        t.code("cron.set", json!({"account": "u1", "jobs": many})),
        Code::Invalid
    );
    assert!(
        !t.dir.path().join("cron/u1").exists(),
        "nothing written on a refusal"
    );
    assert_eq!(
        t.code("cron.remove", json!({"account": "root"})),
        Code::Refused
    );
    // a planted symlink is neither followed nor removed
    std::fs::create_dir(t.dir.path().join("cron")).unwrap();
    std::os::unix::fs::symlink("/etc/passwd", t.dir.path().join("cron/u1")).unwrap();
    assert_eq!(set("u1", job("* * * * *", "x")), Err(Code::Failed));
    assert_eq!(
        t.code("cron.remove", json!({"account": "u1"})),
        Code::Failed
    );
    assert!(t.dir.path().join("cron/u1").is_symlink());
}

// ---- file manager ----------------------------------------------------------------------

fn files_setup() -> (T, std::path::PathBuf) {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    t.call("account.ensure", json!({"name": "u2"})).unwrap();
    std::fs::create_dir(t.dir.path().join("spool")).unwrap();
    let home = t.dir.path().join("u1/data");
    (t, home)
}

#[test]
fn file_manager_operations() {
    let (t, home) = files_setup();
    let f = |op: &str, a: Value| {
        let mut a = a;
        a["account"] = json!("u1");
        t.call(op, a)
    };
    f("file.mkdir", json!({"path": "/www/a.uz/app"})).expect_err("parents are not made");
    f("file.mkdir", json!({"path": "/www/a.uz"})).unwrap();
    f("file.mkdir", json!({"path": "www/a.uz/app"})).unwrap();
    assert_eq!(
        f("file.mkdir", json!({"path": "/www/a.uz"}))
            .unwrap_err()
            .code,
        Code::Exists
    );
    // a new, empty file: never over one that is there
    f("file.touch", json!({"path": "/www/a.uz/new.txt"})).unwrap();
    assert_eq!(
        std::fs::metadata(home.join("www/a.uz/new.txt"))
            .unwrap()
            .len(),
        0
    );
    assert_eq!(
        std::fs::metadata(home.join("www/a.uz/new.txt"))
            .unwrap()
            .permissions()
            .mode()
            & 0o777,
        0o644
    );
    std::fs::write(home.join("www/a.uz/new.txt"), "kept").unwrap();
    assert_eq!(
        f("file.touch", json!({"path": "/www/a.uz/new.txt"}))
            .unwrap_err()
            .code,
        Code::Exists
    );
    assert_eq!(
        std::fs::read_to_string(home.join("www/a.uz/new.txt")).unwrap(),
        "kept"
    );
    f("file.touch", json!({"path": "/www/none/x.txt"})).expect_err("parents are not made");
    f("file.touch", json!({"path": "/../../etc/x"})).expect_err("stays in the home");
    std::fs::remove_file(home.join("www/a.uz/new.txt")).unwrap();
    std::fs::write(home.join("www/a.uz/index.php"), "<?php echo 1;").unwrap();
    std::os::unix::fs::symlink("/etc", home.join("www/a.uz/etc-link")).unwrap();
    let l = f("file.list", json!({"path": "/www/a.uz"})).unwrap();
    let names: Vec<&str> = l["items"]
        .as_array()
        .unwrap()
        .iter()
        .map(|i| i["name"].as_str().unwrap())
        .collect();
    assert_eq!(names, ["app", "etc-link", "index.php"]);
    assert_eq!(l["items"][0]["type"], "dir");
    assert_eq!(l["items"][1]["type"], "link");
    assert_eq!(l["items"][1]["target"], "/etc");
    assert_eq!(l["items"][2]["size"], 13);
    assert_eq!(l["truncated"], false);
    assert!(
        t.commands().iter().any(|c| c == "file-helper as 1001"),
        "run as the account: {:?}",
        t.commands()
    );

    // rename never replaces; copy is deep and never replaces
    f(
        "file.rename",
        json!({"from": "/www/a.uz/index.php", "to": "/www/a.uz/main.php"}),
    )
    .unwrap();
    std::fs::write(home.join("www/a.uz/other.php"), "x").unwrap();
    assert_eq!(
        f(
            "file.rename",
            json!({"from": "/www/a.uz/other.php", "to": "/www/a.uz/main.php"})
        )
        .unwrap_err()
        .code,
        Code::Exists
    );
    assert_eq!(
        std::fs::read_to_string(home.join("www/a.uz/main.php")).unwrap(),
        "<?php echo 1;"
    );
    assert_eq!(
        f(
            "file.rename",
            json!({"from": "/www/a.uz", "to": "/www/a.uz/app/x"})
        )
        .unwrap_err()
        .code,
        Code::Invalid
    );
    let r = f("file.copy", json!({"from": "/www/a.uz", "to": "/www/b.uz"})).unwrap();
    assert_eq!(r["copied"], 5); // the directory, app, the link, two files
    assert!(
        home.join("www/b.uz/etc-link").is_symlink(),
        "a link is copied as a link"
    );
    assert_eq!(
        f("file.copy", json!({"from": "/www/a.uz", "to": "/www/b.uz"}))
            .unwrap_err()
            .code,
        Code::Exists
    );
    assert_eq!(
        f("file.copy", json!({"from": "/www", "to": "/www/c"}))
            .unwrap_err()
            .code,
        Code::Invalid
    );

    // chmod: permission bits only, never through a link
    f(
        "file.chmod",
        json!({"path": "/www/b.uz/main.php", "mode": 0o600}),
    )
    .unwrap();
    assert_eq!(t.mode("u1/data/www/b.uz/main.php"), 0o600);
    for (p, m) in [
        ("/www/b.uz/main.php", 0o4755),
        ("/www/b.uz/etc-link", 0o777),
    ] {
        assert_eq!(
            f("file.chmod", json!({"path": p, "mode": m}))
                .unwrap_err()
                .code,
            Code::Invalid,
            "{p} {m:o}"
        );
    }
    assert_ne!(
        std::fs::metadata("/etc").unwrap().permissions().mode() & 0o777,
        0o777
    );

    // delete: a link goes, not its target; missing paths are fine; never the home
    let r = f(
        "file.delete",
        json!({"paths": ["/www/b.uz/etc-link", "/www/b.uz", "/www/none"]}),
    )
    .unwrap();
    assert_eq!(r["deleted"], 2);
    assert!(std::path::Path::new("/etc/passwd").exists());
    assert!(!home.join("www/b.uz").exists());
    for p in ["/", "", ".", "/./"] {
        assert_eq!(
            f("file.delete", json!({"paths": [p]})).unwrap_err().code,
            Code::Invalid,
            "{p:?}"
        );
    }
    assert!(home.join("www").exists());
}

#[test]
fn file_paths_stay_in_the_home() {
    let (t, home) = files_setup();
    std::fs::write(t.dir.path().join("u2/data/secret"), "u2").unwrap();
    let code = |op: &str, a: Value| {
        let mut a = a;
        a["account"] = json!("u1");
        t.code(op, a)
    };
    for p in [
        "../../u2/data",
        "/www/../../u2/data",
        "..",
        "/..",
        "a/../../b",
        "a\0b",
    ] {
        assert_eq!(
            code("file.list", json!({"path": p})),
            Code::Invalid,
            "{p:?}"
        );
    }
    assert_eq!(
        code(
            "file.delete",
            json!({"paths": ["/www", "../../u2/data/secret"]})
        ),
        Code::Invalid
    );
    assert!(
        home.join("www").exists(),
        "nothing deleted when one path is refused"
    );
    assert_eq!(
        code("file.rename", json!({"from": "/www", "to": "../x"})),
        Code::Invalid
    );
    assert_eq!(
        code("file.list", json!({"path": "x".repeat(4097)})),
        Code::Invalid
    );
    // unknown fields, operations and accounts
    assert_eq!(
        code("file.list", json!({"path": "/", "follow": true})),
        Code::Invalid
    );
    assert_eq!(code("file.exec", json!({"path": "/"})), Code::Unsupported);
    assert_eq!(
        code("file.read", json!({"path": "/", "max": 1})),
        Code::Unsupported,
        "only through the spool"
    );
    assert_eq!(
        code("file.write", json!({"path": "/", "max": 1})),
        Code::Unsupported
    );
    assert_eq!(
        t.code("file.list", json!({"account": "root", "path": "/"})),
        Code::Refused
    );
    assert_eq!(
        t.code("file.list", json!({"account": "nobody9", "path": "/"})),
        Code::NotFound
    );
    assert_eq!(t.code("file.list", json!({"path": "/"})), Code::Invalid);
}

#[test]
fn file_download_and_upload_through_the_spool() {
    let (t, home) = files_setup();
    let spool = t.dir.path().join("spool");
    std::fs::create_dir_all(home.join("www")).unwrap();
    std::fs::write(home.join("www/big.bin"), vec![7u8; 5000]).unwrap();
    let name = "dl0123456789abcdef";
    let r = t
        .call(
            "file.download",
            json!({"account": "u1", "path": "/www/big.bin", "spool": name}),
        )
        .unwrap();
    assert_eq!(r["size"], 5000);
    assert_eq!(std::fs::read(spool.join(name)).unwrap(), vec![7u8; 5000]);
    assert_eq!(t.mode(&format!("spool/{name}")), 0o600);
    // the name is never reused, and a failed download leaves nothing
    assert_eq!(
        t.code(
            "file.download",
            json!({"account": "u1", "path": "/www/big.bin", "spool": name})
        ),
        Code::Exists
    );
    let gone = "dl-missing-0123456789";
    assert_eq!(
        t.code(
            "file.download",
            json!({"account": "u1", "path": "/www/none", "spool": gone})
        ),
        Code::NotFound
    );
    assert!(!spool.join(gone).exists());
    assert_eq!(
        t.code(
            "file.download",
            json!({"account": "u1", "path": "/www", "spool": "dl-dir-0123456789ab"})
        ),
        Code::Invalid
    );

    // upload: the spool file's bytes in place of the file, at once; the spool file is spent
    let up = "up0123456789abcdef";
    std::fs::write(spool.join(up), "new content").unwrap();
    let r = t
        .call(
            "file.upload",
            json!({"account": "u1", "path": "/www/index.html", "spool": up}),
        )
        .unwrap();
    assert_eq!(r["size"], 11);
    assert_eq!(
        std::fs::read_to_string(home.join("www/index.html")).unwrap(),
        "new content"
    );
    assert_eq!(t.mode("u1/data/www/index.html"), 0o644);
    assert!(!spool.join(up).exists());
    // an existing file keeps its mode
    std::fs::set_permissions(
        home.join("www/index.html"),
        std::fs::Permissions::from_mode(0o640),
    )
    .unwrap();
    std::fs::write(spool.join(up), "v2").unwrap();
    t.call(
        "file.upload",
        json!({"account": "u1", "path": "/www/index.html", "spool": up}),
    )
    .unwrap();
    assert_eq!(t.mode("u1/data/www/index.html"), 0o640);
    // too large: refused, the file unchanged, no temporary file left
    std::fs::write(spool.join(up), vec![1u8; (1 << 20) + 1]).unwrap();
    assert_eq!(
        t.code(
            "file.upload",
            json!({"account": "u1", "path": "/www/index.html", "spool": up})
        ),
        Code::Invalid
    );
    assert_eq!(
        std::fs::read_to_string(home.join("www/index.html")).unwrap(),
        "v2"
    );
    let leftovers: Vec<_> = std::fs::read_dir(home.join("www"))
        .unwrap()
        .filter_map(|e| e.ok())
        .filter(|e| e.file_name().to_string_lossy().contains("anvis-"))
        .collect();
    assert!(leftovers.is_empty());
    // a link in the spool is not followed; names are the control plane's tokens
    std::os::unix::fs::symlink("/etc/passwd", spool.join("up-link-0123456789ab")).unwrap();
    assert_ne!(
        t.call(
            "file.upload",
            json!({"account": "u1", "path": "/www/p", "spool": "up-link-0123456789ab"})
        )
        .map(|_| ())
        .unwrap_err()
        .code,
        Code::Invalid
    );
    assert!(!home.join("www/p").exists());
    for bad in ["short", "../../etc/passwd0000", "a/b0123456789abcdef"] {
        assert_eq!(
            t.code(
                "file.upload",
                json!({"account": "u1", "path": "/www/p", "spool": bad})
            ),
            Code::Invalid,
            "{bad}"
        );
    }
}

// ---- DNS (PowerDNS) -------------------------------------------------------------

#[test]
fn dns_names() {
    use crate::dns::{valid_record_name, valid_zone};
    for z in ["a.uz", "xn--80ak6aa92e.com", "sub.example.co.uz"] {
        assert!(valid_zone(z), "{z}");
    }
    for z in [
        "uz",
        "A.uz",
        "a..uz",
        "-a.uz",
        "a.uz.",
        "a_b.uz",
        "a.uz;drop",
        "a uz.uz",
        "",
    ] {
        assert!(!valid_zone(z), "{z}");
    }
    for n in [
        "a.uz",
        "www.a.uz",
        "_dmarc.a.uz",
        "mail._domainkey.a.uz",
        "*.a.uz",
        "x.y.a.uz",
    ] {
        assert!(valid_record_name("a.uz", n), "{n}");
    }
    for n in [
        "b.uz",
        "aa.uz",
        "www.b.uz",
        "x.*.a.uz",
        "www.a.uz.",
        ".a.uz",
        "a'.a.uz",
    ] {
        assert!(!valid_record_name("a.uz", n), "{n}");
    }
}

#[test]
fn dns_record_values() {
    use crate::dns::{Record, check_record};
    let r = |t: &str, c: &str| Record {
        name: "www.a.uz".into(),
        rtype: t.into(),
        content: c.into(),
        ttl: 3600,
        prio: 0,
    };
    for (t, c) in [
        ("A", "203.0.113.7"),
        ("AAAA", "2001:db8::1"),
        ("CNAME", "a.uz"),
        ("MX", "mail.a.uz"),
        ("TXT", "\"v=spf1 a mx ~all\""),
        ("NS", "ns1.example.net"),
        ("SRV", "5 5060 sip.a.uz"),
        ("CAA", "0 issue \"letsencrypt.org\""),
    ] {
        assert!(check_record("a.uz", &r(t, c)).is_ok(), "{t} {c}");
    }
    for (t, c) in [
        ("A", "203.0.113.700"),
        ("A", "a.uz"),
        ("AAAA", "203.0.113.7"),
        ("CNAME", "not a host"),
        ("TXT", "unquoted"),
        ("TXT", "\"line\nbreak\""),
        ("TXT", "\"tab\there\""),
        ("SOA", "a b 1 2 3 4 5"),
        ("PTR", "a.uz"),
        ("SRV", "5 sip.a.uz"),
        ("CAA", "0 evil \"x\""),
    ] {
        assert_eq!(
            check_record("a.uz", &r(t, c)).unwrap_err().code,
            Code::Invalid,
            "{t} {c:?}"
        );
    }
    let mut ttl = r("A", "203.0.113.7");
    ttl.ttl = 5;
    assert!(check_record("a.uz", &ttl).is_err());
    let mut apex = r("CNAME", "b.uz");
    apex.name = "a.uz".into();
    assert!(check_record("a.uz", &apex).is_err(), "a CNAME at the apex");
}

#[test]
fn dns_zone_create_writes_one_transaction() {
    let t = setup();
    // no zone yet: the id lookup answers nothing
    t.call(
        "dns.zone.create",
        json!({"zone": "a.uz", "primary": "ns1.example.net", "hostmaster": "hostmaster.a.uz",
               "serial": 2026121701, "records": [
                   {"name": "a.uz", "type": "A", "content": "203.0.113.7"},
                   {"name": "a.uz", "type": "TXT", "content": "\"it's\""}]}),
    )
    .unwrap();
    let sql = t.ops.sys.st().sql.clone();
    let last = sql.last().unwrap();
    assert!(last.starts_with("USE `powerdns`;\nSTART TRANSACTION;\nINSERT INTO domains (name, type) VALUES ('a.uz', 'NATIVE');"), "{last}");
    assert!(last.contains("VALUES (@d, 'a.uz', 'SOA', 'ns1.example.net hostmaster.a.uz 2026121701 10800 3600 604800 3600', 3600"), "{last}");
    assert!(last.contains("'\"it\\'s\"'"), "quotes escaped: {last}");
    assert!(last.ends_with("COMMIT;\n"));
    // an existing zone is not made again
    t.sql_reply("SELECT id FROM domains WHERE name = 'a.uz'", "7\n");
    assert_eq!(
        t.code(
            "dns.zone.create",
            json!({"zone": "a.uz", "primary": "ns1.example.net",
               "hostmaster": "hostmaster.a.uz", "serial": 1})
        ),
        Code::Exists
    );
}

#[test]
fn dns_record_changes_stay_in_their_zone() {
    let t = setup();
    assert_eq!(
        t.code("dns.record.set", json!({"zone": "a.uz", "record": {"name": "www.a.uz", "type": "A", "content": "203.0.113.7"}})),
        Code::NotFound,
        "no zone"
    );
    t.sql_reply("SELECT id FROM domains WHERE name = 'a.uz'", "7\n");
    t.sql_reply(
        "type = 'SOA' LIMIT 1",
        "70\tns1.example.net hostmaster.a.uz 2026121701 10800 3600 604800 3600\n",
    );
    t.sql_reply("SELECT LAST_INSERT_ID()", "71\n");
    // a name of another zone, through this one
    assert_eq!(
        t.code("dns.record.set", json!({"zone": "a.uz", "record": {"name": "www.b.uz", "type": "A", "content": "203.0.113.7"}})),
        Code::Invalid
    );
    let r = t
        .call("dns.record.set", json!({"zone": "a.uz", "record": {"name": "www.a.uz", "type": "A", "content": "203.0.113.7"}}))
        .unwrap();
    assert_eq!(r["id"], json!(71));
    let last = t.ops.sys.st().sql.last().unwrap().clone();
    assert!(
        last.contains("VALUES (7, 'www.a.uz', 'A', '203.0.113.7', 3600, 0, 0, 1);"),
        "{last}"
    );
    assert!(last.contains("UPDATE records SET content = 'ns1.example.net hostmaster.a.uz 2026121702 10800 3600 604800 3600' WHERE id = 70;"), "serial: {last}");
    // an update names its zone in the WHERE clause and never touches the SOA
    t.sql_reply("WHERE id = 71 AND domain_id = 7 AND type <> 'SOA';", "71\n");
    t.call("dns.record.set", json!({"zone": "a.uz", "id": 71, "record": {"name": "www.a.uz", "type": "A", "content": "203.0.113.8"}}))
        .unwrap();
    let last = t.ops.sys.st().sql.last().unwrap().clone();
    assert!(
        last.contains("WHERE id = 71 AND domain_id = 7 AND type <> 'SOA'"),
        "{last}"
    );
    // a record of another zone: refused before anything is written
    assert_eq!(
        t.code("dns.record.set", json!({"zone": "a.uz", "id": 99, "record": {"name": "www.a.uz", "type": "A", "content": "203.0.113.8"}})),
        Code::NotFound
    );
    assert_eq!(
        t.code("dns.record.delete", json!({"zone": "a.uz", "id": 99})),
        Code::NotFound
    );
}

#[test]
fn dns_cname_stands_alone() {
    let t = setup();
    t.sql_reply("SELECT id FROM domains WHERE name = 'a.uz'", "7\n");
    t.sql_reply("AND name = 'www.a.uz' AND type IS NOT NULL", "71\tA\n");
    assert_eq!(
        t.code("dns.record.set", json!({"zone": "a.uz", "record": {"name": "www.a.uz", "type": "CNAME", "content": "a.uz"}})),
        Code::Exists
    );
    // the A record itself may become a CNAME
    t.sql_reply("WHERE id = 71 AND domain_id = 7 AND type <> 'SOA';", "71\n");
    t.call("dns.record.set", json!({"zone": "a.uz", "id": 71, "record": {"name": "www.a.uz", "type": "CNAME", "content": "a.uz"}}))
        .unwrap();
}

#[test]
fn dns_zone_remove() {
    let t = setup();
    assert_eq!(
        t.call("dns.zone.remove", json!({"zone": "a.uz"})).unwrap()["removed"],
        json!(false)
    );
    t.sql_reply("SELECT id FROM domains WHERE name = 'a.uz'", "7\n");
    assert_eq!(
        t.call("dns.zone.remove", json!({"zone": "a.uz"})).unwrap()["removed"],
        json!(true)
    );
    let last = t.ops.sys.st().sql.last().unwrap().clone();
    assert!(
        last.contains("DELETE FROM records WHERE domain_id = 7;")
            && last.contains("DELETE FROM domains WHERE id = 7;")
    );
    assert_eq!(
        t.code("dns.zone.remove", json!({"zone": "a.uz'; DROP"})),
        Code::Invalid
    );
}

// ---- AnvisGuard (observe) ----------------------------------------------------------

#[test]
fn guard_parses_proc() {
    use crate::guard::parse_proc;
    // a command name with spaces and a parenthesis
    let stat = "4242 (php-fpm: pool (x)) S 1 4242 4242 0 -1 4194560 1200 0 0 0 350 50 0 0 20 0 1 0 100 1000 200";
    let status = "Name:\tphp-fpm\nUid:\t1001\t1001\t1001\t1001\nVmRSS:\t  20480 kB\n";
    let io = "rchar: 10\nwchar: 20\nread_bytes: 4096\nwrite_bytes: 8192\n";
    let p = parse_proc(stat, status, io).unwrap();
    assert_eq!(
        (p.uid, p.ticks, p.rss_kb, p.read_bytes, p.write_bytes),
        (1001, 400, 20480, 4096, 8192)
    );
    // a kernel thread: no VmRSS; no io file (not readable): zeros
    let k = parse_proc(
        "2 (kthreadd) S 0 0 0 0 -1 0 0 0 0 0 7 3 0 0",
        "Uid:\t0\t0\t0\t0\n",
        "",
    )
    .unwrap();
    assert_eq!((k.uid, k.ticks, k.rss_kb), (0, 10, 0));
    assert!(parse_proc("garbage", "", "").is_none());
}

#[test]
fn guard_usage_sums_per_account() {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    t.call("account.ensure", json!({"name": "u2"})).unwrap();
    let uid1 = t.ops.sys.st().users["u1"].uid;
    let uid2 = t.ops.sys.st().users["u2"].uid;
    let p = |uid, rss, ticks| crate::guard::ProcSample {
        uid,
        rss_kb: rss,
        ticks,
        read_bytes: 1,
        write_bytes: 2,
    };
    t.ops.sys.st().procs = vec![
        p(uid1, 1000, 50),
        p(uid1, 3000, 25),
        p(uid2, 500, 5),
        p(0, 99999, 99999),
    ];
    let r = t
        .call(
            "guard.usage",
            json!({"accounts": ["u1", "u2", "root", "nosuch"]}),
        )
        .unwrap();
    assert_eq!(r["clk_tck"], json!(100));
    assert_eq!(
        r["accounts"]["u1"],
        json!({"procs": 2, "rss_kb": 4000, "ticks": 75, "read_bytes": 2, "write_bytes": 4})
    );
    assert_eq!(r["accounts"]["u2"]["procs"], json!(1));
    // root's processes are nobody's account; names that are not hosting accounts are missing
    assert!(r["accounts"].get("root").is_none());
    assert_eq!(r["missing"], json!(["root", "nosuch"]));
}

#[test]
fn the_mysql_version_as_the_server_reports_it() {
    let t = mail_setup();
    t.sql_reply("SELECT VERSION()", "8.0.46-cll-lve\n");
    let r = t.call("db.version", json!({})).unwrap();
    assert_eq!(r["version"], "8.0.46-cll-lve");
    assert_eq!(t.sql(), ["SELECT VERSION();"]);
    // anything else is refused rather than passed on to the pages
    let t = mail_setup();
    t.sql_reply("SELECT VERSION()", "8.0<script>\n");
    assert!(t.call("db.version", json!({})).is_err());
}

// ---- the account's container ---------------------------------------------------------

const HOST_CPUINFO: &str = "processor\t: 0\nvendor_id\t: AuthenticAMD\nmodel name\t: AMD EPYC-Genoa Processor\nphysical id\t: 3\nsiblings\t: 8\ncore id\t: 5\ncpu cores\t: 8\nflags\t\t: fpu sse2 hypervisor avx\n\nprocessor\t: 1\nmodel name\t: AMD EPYC-Genoa Processor\nflags\t\t: fpu hypervisor\n\nprocessor\t: 2\nmodel name\t: AMD EPYC-Genoa Processor\nflags\t\t: fpu\n\n";

#[test]
fn cpuinfo_shows_the_accounts_processors_and_no_virtual_machine() {
    let c = crate::container::clean_cpuinfo(HOST_CPUINFO, 2);
    assert_eq!(c.matches("processor\t:").count(), 2, "{c}");
    assert!(!c.contains("hypervisor") && !c.contains("Genoa"), "{c}");
    assert!(c.contains("model name\t: AMD EPYC Processor\n"), "{c}");
    assert!(
        c.contains("physical id\t: 0\n") && c.contains("siblings\t: 2\n"),
        "{c}"
    );
    assert!(
        c.contains("cpu cores\t: 2\n") && c.contains("core id\t: 0\n"),
        "{c}"
    );
    assert!(c.contains("flags\t: fpu sse2 avx\n"), "{c}");
    // more than the server has: all of them
    assert_eq!(
        crate::container::clean_cpuinfo(HOST_CPUINFO, 9)
            .matches("processor\t:")
            .count(),
        3
    );
    let m =
        |s: &str| crate::container::clean_cpuinfo(&format!("processor : 0\nmodel name : {s}\n"), 1);
    assert!(m("Intel Xeon Processor (Cascadelake)").contains(": Intel Xeon Processor\n"));
    assert!(m("QEMU Virtual CPU version 2.5+").contains(": CPU version 2.5+\n"));
    assert!(m("Common KVM processor").contains(": processor\n"));
}

#[test]
fn the_container_sees_its_own_limits_and_not_the_server() {
    let t = setup();
    let p = |s: &str| t.dir.path().join(s);
    std::fs::write(p("cpuinfo"), HOST_CPUINFO).unwrap();
    for f in [
        "proc/meminfo",
        "proc/uptime",
        "sys/devices/system/cpu/online",
    ] {
        std::fs::create_dir_all(p("lxcfs").join(f).parent().unwrap()).unwrap();
        std::fs::write(p("lxcfs").join(f), "x").unwrap();
    }
    std::fs::create_dir_all(p("sys/dmi")).unwrap();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    let lim =
        |cpu: u32| json!({"account": "u1", "limits": {"cpu": cpu, "memory_mb": 512, "nproc": 50}});
    t.call("container.ensure", lim(150)).unwrap();
    let run = t
        .ops
        .sys
        .st()
        .commands
        .iter()
        .find(|c| c.contains("docker run"))
        .unwrap()
        .clone();
    let state = p("accounts/u1");
    let lx = p("lxcfs");
    for want in [
        format!(
            "--volume={}:/proc/cpuinfo:ro",
            state.join("cpuinfo").display()
        ),
        format!(
            "--volume={}:/proc/meminfo:ro",
            lx.join("proc/meminfo").display()
        ),
        format!(
            "--volume={}:/proc/uptime:ro",
            lx.join("proc/uptime").display()
        ),
        format!(
            "--volume={}:/sys/devices/system/cpu/online:ro",
            lx.join("sys/devices/system/cpu/online").display()
        ),
        format!(
            "--mount=type=tmpfs,destination={},tmpfs-size=4096,tmpfs-mode=0555,readonly",
            p("sys/dmi").display()
        ),
    ] {
        assert!(run.contains(&want), "{want} not in {run}");
    }
    // what LXCFS does not offer and what the server does not have are left out
    assert!(
        !run.contains("/proc/loadavg") && !run.contains("sys/none"),
        "{run}"
    );
    let info = std::fs::read_to_string(state.join("cpuinfo")).unwrap();
    assert_eq!(info.matches("processor").count(), 2, "{info}");
    assert!(run.contains("--env=OMP_NUM_THREADS=2"), "{run}");
    // a new CPU limit with as many processors is applied in place, in the same file
    let ino =
        |f: &std::path::Path| std::os::unix::fs::MetadataExt::ino(&std::fs::metadata(f).unwrap());
    let before = ino(&state.join("cpuinfo"));
    assert_eq!(
        t.call("container.ensure", lim(200)).unwrap()["action"],
        "updated"
    );
    assert_eq!(ino(&state.join("cpuinfo")), before);
    // fewer processors: a new container that counts them
    assert_eq!(
        t.call("container.ensure", lim(100)).unwrap()["action"],
        "recreated"
    );
    let info = std::fs::read_to_string(state.join("cpuinfo")).unwrap();
    assert_eq!(info.matches("processor").count(), 1, "{info}");
    let run = t
        .ops
        .sys
        .st()
        .commands
        .iter()
        .rev()
        .find(|c| c.contains("docker run"))
        .unwrap()
        .clone();
    assert!(run.contains("--env=OMP_NUM_THREADS=1"), "{run}");
}

#[test]
fn container_made_updated_and_recreated() {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    let lim = |cpu: u32, mem: u32, io: u32| json!({"cpu": cpu, "memory_mb": mem, "io_kbps": io, "nproc": 50});
    let ensure = |l: Value| t.call("container.ensure", json!({"account": "u1", "limits": l}));
    let r = ensure(lim(100, 512, 1024)).unwrap();
    assert_eq!(r["action"], "created");
    assert_eq!(r["container"], "anvis-u1");
    let run = t
        .ops
        .sys
        .st()
        .commands
        .iter()
        .find(|c| c.contains("docker run"))
        .unwrap()
        .clone();
    let uid = t.ops.sys.st().users["u1"].uid;
    for want in [
        format!("--user={uid}:{uid}").as_str(),
        "--read-only",
        "--cap-drop=ALL",
        "--security-opt=no-new-privileges",
        "--network=anvis-hosting",
        "--cpus=1.00",
        "--memory=512m",
        "--memory-swap=512m",
        "--pids-limit=50",
        "--device-read-bps=/dev/vda:1024kb",
        "--device-write-bps=/dev/vda:1024kb",
        "--volume=/var/lib/mysql:/var/lib/mysql:ro",
        "anvis-runtime:1",
    ] {
        assert!(run.contains(want), "{want} not in {run}");
    }
    let home = format!("{}", t.dir.path().join("u1/data").display());
    assert!(run.contains(&format!("--volume={home}:{home} ")), "{run}");
    assert!(
        !run.contains("--privileged") && !run.contains("docker.sock"),
        "{run}"
    );
    // the network is made once, without traffic between containers
    assert!(
        t.ops
            .sys
            .st()
            .commands
            .iter()
            .any(|c| c.contains("network create")
                && c.contains("enable_icc=false")
                && c.contains("bridge.name=anvis0"))
    );

    // the same again: nothing happens
    assert_eq!(ensure(lim(100, 512, 1024)).unwrap()["action"], "unchanged");
    // CPU and memory change in place
    assert_eq!(ensure(lim(250, 1024, 1024)).unwrap()["action"], "updated");
    let up = t.ops.sys.st().commands.last().unwrap().clone();
    assert!(
        up.contains(
            "update --cpus 2.50 --memory 1024m --memory-swap 1024m --pids-limit 50 anvis-u1"
        ),
        "{up}"
    );
    // an IO limit needs a new container
    assert_eq!(ensure(lim(250, 1024, 2048)).unwrap()["action"], "recreated");
    assert!(
        t.ops
            .sys
            .st()
            .commands
            .iter()
            .any(|c| c.ends_with("rm --force anvis-u1"))
    );

    // suspended: stopped, kept; resumed: started
    t.call(
        "container.ensure",
        json!({"account": "u1", "limits": lim(250, 1024, 2048), "suspended": true}),
    )
    .unwrap();
    assert!(!t.ops.sys.st().containers["anvis-u1"].2);
    ensure(lim(250, 1024, 2048)).unwrap();
    assert!(t.ops.sys.st().containers["anvis-u1"].2);

    let s = t
        .call("container.status", json!({"account": "u1"}))
        .unwrap();
    assert_eq!(s["running"], true);
    assert_eq!(s["PIDs"], "7");

    assert_eq!(
        t.call("container.remove", json!({"account": "u1"}))
            .unwrap()["removed"],
        true
    );
    assert_eq!(
        t.call("container.remove", json!({"account": "u1"}))
            .unwrap()["removed"],
        false
    );
    assert!(t.dir.path().join("u1/data").exists(), "the home stays");
}

#[test]
fn container_refuses_what_it_must() {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    let code = |a: Value| t.code("container.ensure", a);
    let lim = json!({"cpu": 100, "memory_mb": 512, "nproc": 50});
    assert_eq!(
        code(json!({"account": "root", "limits": lim})),
        Code::Refused
    );
    assert_eq!(
        code(json!({"account": "nobody1", "limits": lim})),
        Code::NotFound
    );
    for bad in [
        json!({"cpu": 0, "memory_mb": 512, "nproc": 50}),
        json!({"cpu": 100, "memory_mb": 8, "nproc": 50}),
        json!({"cpu": 100, "memory_mb": 512, "nproc": 1}),
        json!({"cpu": 100, "memory_mb": 512, "nproc": 50, "privileged": true}),
    ] {
        assert_eq!(
            code(json!({"account": "u1", "limits": bad})),
            Code::Invalid,
            "{bad}"
        );
    }
    assert!(
        !t.ops
            .sys
            .st()
            .commands
            .iter()
            .any(|c| c.contains("docker run"))
    );
}

#[test]
fn container_apps() {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    let home = t.dir.path().join("u1/data");
    let lim = json!({"cpu": 100, "memory_mb": 512, "nproc": 50});
    t.call("container.ensure", json!({"account": "u1", "limits": lim}))
        .unwrap();
    let run = t
        .ops
        .sys
        .st()
        .commands
        .iter()
        .find(|c| c.contains("docker run"))
        .unwrap()
        .clone();
    let state = t.dir.path().join("accounts/u1");
    assert!(
        run.contains(&format!(
            "--volume={}:/etc/anvis/account:ro",
            state.display()
        )),
        "{run}"
    );

    let r = t
        .call(
            "container.apps",
            json!({"account": "u1", "php": ["8.3", "7.4", "8.3"], "php_max_children": 6,
                   "redis": {"enabled": true, "maxmemory_mb": 32},
                   "apps": [{"name": "bot", "command": "python bot.py", "cwd": format!("{}/www/bot", home.display()),
                             "python": "3.12", "env": {"TOKEN_FILE": "t"}},
                            {"name": "web", "command": "node app.js", "node": "22", "socket": true}]}),
        )
        .unwrap();
    assert_eq!(r["reloaded"], true);
    let doc: Value =
        serde_json::from_str(&std::fs::read_to_string(state.join("apps.json")).unwrap()).unwrap();
    assert_eq!(doc["php"], json!(["8.3", "7.4"]));
    assert_eq!(doc["php_max_children"], 6);
    assert_eq!(doc["apps"][1]["cwd"], json!(home.display().to_string()));
    assert_eq!(doc["redis"]["maxmemory_mb"], 32);
    assert_eq!(
        std::fs::metadata(state.join("apps.json"))
            .unwrap()
            .permissions()
            .mode()
            & 0o777,
        0o644
    );
    assert!(
        t.ops
            .sys
            .st()
            .commands
            .last()
            .unwrap()
            .ends_with("anvis-init ctl reload")
    );

    let s = t
        .call("container.apps.status", json!({"account": "u1"}))
        .unwrap();
    assert_eq!(s["procs"][0]["name"], "bot");
    t.call(
        "container.app.restart",
        json!({"account": "u1", "name": "bot"}),
    )
    .unwrap();
    assert_eq!(
        t.code(
            "container.app.restart",
            json!({"account": "u1", "name": "nothing"})
        ),
        Code::NotFound
    );
    let log = t
        .call("container.app.log", json!({"account": "u1", "name": "bot"}))
        .unwrap();
    assert_eq!(log["text"], "line 1\nline 2\n");
    let last = t.ops.sys.st().commands.last().unwrap().clone();
    assert!(
        last.contains("exec --user")
            && last.ends_with(&format!("{}/logs/apps/bot.log", home.display())),
        "{last}"
    );
    assert_eq!(
        t.code(
            "container.app.log",
            json!({"account": "u1", "name": "../x"})
        ),
        Code::Invalid
    );

    let bad = |apps: Value, php: Value| {
        t.code(
            "container.apps",
            json!({"account": "u1", "php": php, "apps": apps}),
        )
    };
    for (apps, php) in [
        (json!([]), json!(["5.6"])),
        (json!([{"name": "../x", "command": "a"}]), json!([])),
        (json!([{"name": "php83", "command": "a"}]), json!([])),
        (json!([{"name": "a", "command": "x\ny"}]), json!([])),
        (
            json!([{"name": "a", "command": "x", "cwd": "/etc"}]),
            json!([]),
        ),
        (
            json!([{"name": "a", "command": "x", "cwd": format!("{}/../u2", home.display())}]),
            json!([]),
        ),
        (
            json!([{"name": "a", "command": "x", "python": "2.7"}]),
            json!([]),
        ),
        (
            json!([{"name": "a", "command": "x", "node": "8"}]),
            json!([]),
        ),
        (
            json!([{"name": "a", "command": "x", "env": {"A B": "1"}}]),
            json!([]),
        ),
        (
            json!([{"name": "a", "command": "x"}, {"name": "a", "command": "y"}]),
            json!([]),
        ),
    ] {
        assert_eq!(
            bad(apps.clone(), php.clone()),
            Code::Invalid,
            "{apps} {php}"
        );
    }
}

#[test]
fn ssh_access_and_the_gate_request() {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    t.call("ssh.access", json!({"account": "u1", "enabled": true}))
        .unwrap();
    assert!(t.ops.sys.st().groups.contains_key("anvis-ssh"));
    assert!(
        t.ops
            .sys
            .st()
            .members
            .contains(&("anvis-ssh".into(), "u1".into()))
    );
    t.call("ssh.access", json!({"account": "u1", "enabled": false}))
        .unwrap();
    // removing again is done already
    t.call("ssh.access", json!({"account": "u1", "enabled": false}))
        .unwrap();
    assert!(t.ops.sys.st().members.is_empty());
    assert_eq!(
        t.code("ssh.access", json!({"account": "root", "enabled": true})),
        Code::Refused
    );
    assert_eq!(
        t.code("ssh.access", json!({"account": "nobody9", "enabled": true})),
        Code::NotFound
    );

    use crate::ssh::{Hello, MAX_SESSIONS, Slot, exec_argv, parse_hello};
    let h = parse_hello(br#"{"tty": true, "term": "xterm-256color"}"#).unwrap();
    assert_eq!(
        h,
        Hello {
            tty: true,
            command: None,
            term: Some("xterm-256color".into()),
            cron: false,
        }
    );
    for bad in [
        &br#"{"term": "x; rm"}"#[..],
        br#"{"command": "a\u0000b"}"#,
        br#"{"account": "root"}"#,
        b"not json",
    ] {
        assert!(
            parse_hello(bad).is_err(),
            "{}",
            String::from_utf8_lossy(bad)
        );
    }
    let u = user("u1", 1500, 1500, "/var/www/u1/data");
    let sftp = parse_hello(br#"{"command": "/usr/libexec/openssh/sftp-server"}"#).unwrap();
    let argv = exec_argv(
        "/usr/bin/docker",
        "anvis-u1",
        &u,
        "/var/www/u1/data",
        &sftp,
        false,
    );
    assert_eq!(
        argv.join(" "),
        "/usr/bin/docker exec -i --user=1500:1500 --workdir=/var/www/u1/data --env=HOME=/var/www/u1/data \
--env=USER=u1 --env=LOGNAME=u1 --env=SHELL=/bin/bash --env=TERM=xterm anvis-u1 /usr/libexec/openssh/sftp-server"
    );
    let isftp = parse_hello(br#"{"command": "internal-sftp"}"#).unwrap();
    let argv = exec_argv(
        "/usr/bin/docker",
        "anvis-u1",
        &u,
        "/var/www/u1/data",
        &isftp,
        false,
    );
    assert_eq!(argv.last().unwrap(), "/usr/libexec/openssh/sftp-server");
    let rsync = parse_hello(br#"{"command": "rsync --server -e.LsfxCIvu . www"}"#).unwrap();
    let argv = exec_argv(
        "/usr/bin/docker",
        "anvis-u1",
        &u,
        "/var/www/u1/data",
        &rsync,
        false,
    );
    assert_eq!(
        argv[argv.len() - 3..],
        ["-l", "-c", "rsync --server -e.LsfxCIvu . www"]
    );
    let argv = exec_argv(
        "/usr/bin/docker",
        "anvis-u1",
        &u,
        "/var/www/u1/data",
        &h,
        true,
    );
    assert!(
        argv[3] == "-t"
            && argv.last().unwrap() == "-l"
            && argv.contains(&"--env=TERM=xterm-256color".to_string())
    );

    // sessions of one account are counted, others are not affected
    let held: Vec<_> = (0..MAX_SESSIONS)
        .map(|_| Slot::take(424242).unwrap())
        .collect();
    assert!(Slot::take(424242).is_none());
    assert!(Slot::take(424243).is_some());
    drop(held);
    assert!(Slot::take(424242).is_some());
}

#[test]
fn postgres_databases_and_roles() {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    let scram = "SCRAM-SHA-256$4096:c2FsdHNhbHQ=$c3RvcmVkLWtleQ==:c2VydmVyLWtleQ==";
    // the database: closed to PUBLIC
    t.call("pg.db.create", json!({"account": "u1", "name": "u1_app"}))
        .unwrap();
    let sql = t.ops.sys.st().sql.join("\n");
    assert!(
        sql.contains("CREATE DATABASE \"u1_app\" TEMPLATE template0")
            && sql.contains("REVOKE ALL ON DATABASE \"u1_app\" FROM PUBLIC")
            && sql.contains("REVOKE CONNECT, TEMPORARY ON DATABASE postgres FROM PUBLIC"),
        "{sql}"
    );
    // a role: created with its verifier, given the database, owning it
    t.ops.sys.st().sql.clear();
    t.ops.sys.st().sql_replies.push((
        "FROM pg_database WHERE datname = 'u1_app'".into(),
        "1\n".into(),
    ));
    t.call("pg.user.set", json!({"account": "u1", "name": "u1_app", "hash": scram, "grant": ["u1_app"], "conn_limit": 15})).unwrap();
    let sql = t.ops.sys.st().sql.join("\n");
    assert!(sql.contains(&format!("CREATE ROLE \"u1_app\" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '{scram}' CONNECTION LIMIT 15")), "{sql}");
    assert!(
        sql.contains("GRANT ALL ON DATABASE \"u1_app\" TO \"u1_app\"") && sql.contains("OWNER TO"),
        "{sql}"
    );
    assert!(
        sql.contains("[u1_app] GRANT ALL ON SCHEMA public TO \"u1_app\""),
        "{sql}"
    );

    let code = |op: &str, a: Value| t.code(op, a);
    // not the account's names, not a verifier, a database that is not there
    for (op, a) in [
        ("pg.db.create", json!({"account": "u1", "name": "postgres"})),
        ("pg.db.create", json!({"account": "u1", "name": "u2_x"})),
        (
            "pg.db.create",
            json!({"account": "u1", "name": "u1_X\"; DROP"}),
        ),
        (
            "pg.user.set",
            json!({"account": "u1", "name": "u1_b", "hash": "md5abc"}),
        ),
        (
            "pg.user.set",
            json!({"account": "u1", "name": "u1_b", "hash": "SCRAM-SHA-256$4096:a'b$c:d"}),
        ),
        (
            "pg.user.set",
            json!({"account": "u1", "name": "u1_b", "hash": scram, "grant": ["u2_db"]}),
        ),
        (
            "pg.user.set",
            json!({"account": "u1", "name": "u1_b", "hash": scram, "conn_limit": 0}),
        ),
        ("pg.user.set", json!({"account": "u1", "name": "u1_new"})),
    ] {
        assert_eq!(code(op, a.clone()), Code::Invalid, "{op} {a}");
    }
    assert_eq!(
        code("pg.db.create", json!({"account": "root", "name": "root_x"})),
        Code::Refused
    );
    assert_eq!(
        code(
            "pg.user.set",
            json!({"account": "u1", "name": "u1_b", "hash": scram, "grant": ["u1_gone"]})
        ),
        Code::NotFound
    );
    // an existing database is not made again
    assert_eq!(
        code("pg.db.create", json!({"account": "u1", "name": "u1_app"})),
        Code::Exists
    );

    // suspended: its roles cannot log in; resumed: they can
    t.ops.sys.st().sql.clear();
    t.ops.sys.st().sql_replies.insert(
        0,
        (
            "SELECT rolname FROM pg_roles WHERE rolname LIKE".into(),
            "u1_app\nu1_two\npostgres\n".into(),
        ),
    );
    let r = t
        .call("pg.suspend", json!({"account": "u1", "suspended": true}))
        .unwrap();
    assert_eq!(r["roles"], 2);
    let sql = t.ops.sys.st().sql.join("\n");
    assert!(
        sql.contains("ALTER ROLE \"u1_app\" NOLOGIN")
            && sql.contains("pg_terminate_backend")
            && !sql.contains("\"postgres\""),
        "{sql}"
    );

    // dropped: what it owns goes to the superuser first, in each database
    t.ops.sys.st().sql.clear();
    t.ops.sys.st().sql_replies.insert(
        0,
        (
            "FROM pg_roles WHERE rolname = 'u1_app'".into(),
            "1\n".into(),
        ),
    );
    t.call(
        "pg.user.drop",
        json!({"account": "u1", "name": "u1_app", "databases": ["u1_app"]}),
    )
    .unwrap();
    let sql = t.ops.sys.st().sql.join("\n");
    assert!(
        sql.contains("[u1_app] REASSIGN OWNED BY \"u1_app\" TO CURRENT_USER")
            && sql.contains("DROP ROLE \"u1_app\""),
        "{sql}"
    );
    t.call("pg.db.drop", json!({"account": "u1", "name": "u1_app"}))
        .unwrap();
    assert!(
        t.ops
            .sys
            .st()
            .sql
            .last()
            .unwrap()
            .contains("DROP DATABASE \"u1_app\" WITH (FORCE)")
    );
}

#[test]
fn mysql_limits_and_the_watchdog() {
    let t = setup();
    t.call("account.ensure", json!({"name": "u1"})).unwrap();
    // the plan's limits with a new user
    t.call(
        "db.user.set",
        json!({"account": "u1", "name": "u1_a", "hash": format!("*{}", "A".repeat(40)),
        "limits": {"max_user_connections": 20, "max_queries_per_hour": 50000}}),
    )
    .unwrap();
    let sql = t.ops.sys.st().sql.join("\n");
    assert!(sql.contains("ALTER USER 'u1_a'@'localhost' WITH MAX_USER_CONNECTIONS 20 MAX_QUERIES_PER_HOUR 50000 MAX_UPDATES_PER_HOUR 0 MAX_CONNECTIONS_PER_HOUR 0"), "{sql}");
    // and on every user of the account
    t.ops.sys.st().sql.clear();
    t.ops.sys.st().sql_replies.insert(
        0,
        (
            "SELECT user, host FROM mysql.user WHERE user LIKE 'u1\\_%'".into(),
            "u1_a\tlocalhost\nu1_b\tdsbl_localhost\nu2_x\tlocalhost\n".into(),
        ),
    );
    let r = t
        .call(
            "db.limits",
            json!({"account": "u1", "limits": {"max_user_connections": 5}}),
        )
        .unwrap();
    assert_eq!(r["users"], 2);
    let sql = t.ops.sys.st().sql.join("\n");
    assert!(
        sql.contains("ALTER USER 'u1_b'@'dsbl_localhost' WITH MAX_USER_CONNECTIONS 5")
            && !sql.contains("u2_x'@"),
        "{sql}"
    );
    assert_eq!(
        t.code(
            "db.limits",
            json!({"account": "u1", "limits": {"max_user_connections": 20000}})
        ),
        Code::Invalid
    );
    assert_eq!(
        t.code("db.limits", json!({"account": "root", "limits": {}})),
        Code::Refused
    );

    // the watchdog: only the accounts' users, one KILL each
    t.ops.sys.st().sql.clear();
    t.ops.sys.st().sql_replies.insert(0, ("FROM information_schema.processlist".into(),
        "11\tu1_a\t400\n12\troot\t9000\n13\tpowerdns\t700\n14\tu1_S69A1B2C30001\t301\n15\tnobody_x\t500\n".into()));
    let r = t.call("db.watchdog", json!({"max_seconds": 300})).unwrap();
    let stopped = r["stopped"].as_array().unwrap();
    assert_eq!(stopped.len(), 2, "{r}");
    let sql = t.ops.sys.st().sql.join("\n");
    assert!(
        sql.contains("time >= 300")
            && sql.contains("KILL QUERY 11;")
            && sql.contains("KILL QUERY 14;"),
        "{sql}"
    );
    assert!(
        !sql.contains("KILL QUERY 12")
            && !sql.contains("KILL QUERY 13")
            && !sql.contains("KILL QUERY 15"),
        "{sql}"
    );
    assert_eq!(
        t.code("db.watchdog", json!({"max_seconds": 1})),
        Code::Invalid
    );
}

#[test]
fn the_panels_own_certificate() {
    let t = web_setup();
    // before cut-over there is none: nothing to renew, nothing to replace
    let r = t.call("panel.cert.info", json!({})).unwrap();
    assert_eq!(r["present"], false);
    let (cert, key) = (pem("CERTIFICATE", "pubN"), pem("PRIVATE KEY", "pubN"));
    assert_eq!(
        t.code("panel.cert.install", json!({"cert": cert, "key": key})),
        Code::Invalid
    );

    let base = t.dir.path().join("tls");
    std::fs::create_dir_all(&base).unwrap();
    let old = pem("CERTIFICATE", "pubSoon");
    std::fs::write(base.join("panel.crt"), &old).unwrap();
    std::fs::write(base.join("panel.key"), pem("PRIVATE KEY", "pubSoon")).unwrap();
    let r = t
        .call("panel.cert.info", json!({"within_days": 30}))
        .unwrap();
    assert_eq!(
        r,
        json!({"present": true, "due": true, "names": ["panel.example.uz"]})
    );
    assert_eq!(
        t.code("panel.cert.info", json!({"within_days": 0})),
        Code::Invalid
    );

    // a key of another certificate is refused, the old files stay
    let other = pem("PRIVATE KEY", "pubX");
    assert_eq!(
        t.code("panel.cert.install", json!({"cert": cert, "key": other})),
        Code::Invalid
    );
    assert_eq!(t.read("tls/panel.crt").unwrap(), old);
    // nginx refuses: the old files come back
    t.ops.sys.st().fail_next = Some("nginx".into());
    assert_eq!(
        t.code("panel.cert.install", json!({"cert": cert, "key": key})),
        Code::Failed
    );
    assert_eq!(t.read("tls/panel.crt").unwrap(), old);
    // installed with its chain, 0600, nginx reloaded
    let chain = pem("CERTIFICATE", "pubI");
    let r = t
        .call(
            "panel.cert.install",
            json!({"cert": cert, "chain": chain, "key": key}),
        )
        .unwrap();
    assert_eq!(r["changed"], true);
    assert_eq!(t.read("tls/panel.crt").unwrap(), format!("{cert}{chain}"));
    assert_eq!(t.read("tls/panel.key").unwrap(), key);
    assert_eq!(t.mode("tls/panel.key"), 0o600);
    assert!(t.commands().iter().any(|c| c == "/usr/sbin/nginx -t"));
    assert_eq!(t.count("/usr/sbin/nginx -s reload"), 1);
    let r = t.call("panel.cert.info", json!({})).unwrap();
    assert_eq!(r["due"], false);
    // the same again changes nothing
    let r = t
        .call(
            "panel.cert.install",
            json!({"cert": cert, "chain": chain, "key": key}),
        )
        .unwrap();
    assert_eq!(r["changed"], false);
}

#[test]
fn sites_traffic_from_the_nginx_log() {
    let t = web_setup();
    let log = t.dir.path().join("traffic.log");
    let aside = t.dir.path().join("traffic.log.work");
    let reopens = |t: &T| {
        t.commands()
            .iter()
            .filter(|c| c.ends_with("nginx -s reopen"))
            .count()
    };
    // nothing logged yet: nothing to set aside, nginx left alone
    let r = t.call("web.traffic", json!({})).unwrap();
    assert_eq!(
        r,
        json!({"hosts": {}, "lines": 0, "skipped": 0, "pending": false})
    );
    assert_eq!(reopens(&t), 0);

    // the first call sets the log aside (nginx reopens it) and counts it on the next one
    std::fs::write(&log, "a.uz 100 900\n_ 1 1\n").unwrap();
    let r = t.call("web.traffic", json!({})).unwrap();
    assert_eq!(r["hosts"], json!({}));
    assert_eq!(r["pending"], true);
    assert!(!log.exists() && aside.exists());
    assert_eq!(reopens(&t), 1);
    // a worker still writing to the old file: those lines count too
    use std::io::Write;
    std::fs::OpenOptions::new()
        .append(true)
        .open(&aside)
        .unwrap()
        .write_all(b"a.uz 0 1000\nb.uz 5 5\n")
        .unwrap();
    std::fs::write(&log, "b.uz 10 10\n").unwrap();
    let r = t.call("web.traffic", json!({})).unwrap();
    assert_eq!(r["hosts"], json!({"a.uz": 2000, "b.uz": 10}));
    assert_eq!(
        (r["lines"].clone(), r["skipped"].clone()),
        (json!(4), json!(1))
    );
    assert_eq!(reopens(&t), 2);
    let r = t.call("web.traffic", json!({})).unwrap();
    assert_eq!(r["hosts"], json!({"b.uz": 20}));
    assert!(!aside.exists(), "a counted file is removed");

    // a stopped nginx is not asked to reopen: it writes nothing meanwhile
    std::fs::write(&log, "c.uz 1 1\n").unwrap();
    t.ops.sys.st().stopped.push("nginx".into());
    t.call("web.traffic", json!({})).unwrap();
    assert_eq!(reopens(&t), 2);
    t.ops.sys.st().stopped.clear();
    assert_eq!(
        t.call("web.traffic", json!({})).unwrap()["hosts"],
        json!({"c.uz": 2})
    );
}

#[test]
fn lve_apply_sets_cagefs_and_plan_limits_only_where_cloudlinux_is() {
    let t = setup();
    t.call("account.ensure", json!({"name": "uxs1"})).unwrap();
    let limits = json!({"name": "uxs1", "cagefs": true, "speed": 50, "pmem_mb": 512, "ep": 8,
        "nproc": 30, "io_kb": 512});
    // a node without CloudLinux: nothing runs, and the answer says so
    let r = t.call("lve.apply", limits.clone()).unwrap();
    assert_eq!(r, json!({"lve": false, "cagefs": false}));
    let sbin = t.dir.path().join("sbin");
    std::fs::create_dir_all(&sbin).unwrap();
    std::fs::write(sbin.join("lvectl"), "").unwrap();
    std::fs::write(sbin.join("cagefsctl"), "").unwrap();
    let r = t.call("lve.apply", limits).unwrap();
    assert_eq!(r, json!({"lve": true, "cagefs": true}));
    let cmds = t.ops.sys.st().commands.clone();
    let tool = |c: &str| c.split_once("/sbin/").map(|(_, rest)| rest.to_string());
    let ran: Vec<String> = cmds
        .iter()
        .filter_map(|c| tool(c))
        .filter(|c| c.starts_with("lvectl") || c.starts_with("cagefsctl"))
        .collect();
    assert_eq!(
        ran,
        [
            "cagefsctl --enable uxs1",
            "lvectl set-user uxs1 --speed=50% --pmem=512M --maxEntryProcs=8 --nproc=30 --io=512 --save-username"
        ]
    );
    // CageFS off for an account whose plan says so; no limits given: none set
    t.call("lve.apply", json!({"name": "uxs1"})).unwrap();
    assert_eq!(
        t.count(&format!(
            "{} --disable uxs1",
            sbin.join("cagefsctl").display()
        )),
        1
    );
    assert_eq!(
        t.count(&format!("{} set-user", sbin.join("lvectl").display())),
        1
    );
    // an account being deleted goes back to the defaults, and CageFS keeps nothing of it
    let cage = t.dir.path().join("cagefs");
    for d in ["01", "47"] {
        std::fs::create_dir_all(cage.join(d)).unwrap();
    }
    std::fs::write(cage.join("47/uxs1.lock"), "").unwrap();
    std::fs::create_dir_all(cage.join("47/uxs1/etc")).unwrap();
    std::fs::write(cage.join("47/uxs10.lock"), "").unwrap();
    let outside = t.dir.path().join("outside");
    std::fs::create_dir_all(&outside).unwrap();
    std::fs::write(outside.join("keep"), "").unwrap();
    std::os::unix::fs::symlink(&outside, cage.join("01/uxs1")).unwrap();
    t.call("lve.apply", json!({"name": "uxs1", "remove": true}))
        .unwrap();
    assert!(!cage.join("47/uxs1.lock").exists());
    assert!(!cage.join("47/uxs1").exists());
    assert!(cage.join("01/uxs1").symlink_metadata().is_err());
    assert!(outside.join("keep").exists(), "a link is never followed");
    assert!(cage.join("47/uxs10.lock").exists(), "only that account's");
    assert_eq!(
        t.count(&format!(
            "{} delete-user uxs1",
            sbin.join("lvectl").display()
        )),
        1
    );
    assert_eq!(
        t.count(&format!(
            "{} --disable uxs1",
            sbin.join("cagefsctl").display()
        )),
        2
    );
    // only managed accounts
    assert_eq!(t.code("lve.apply", json!({"name": "root"})), Code::Refused);
}
