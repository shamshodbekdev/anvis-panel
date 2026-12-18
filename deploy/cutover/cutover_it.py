#!/usr/bin/env python3
"""anvis-cutover against a stand-in of a server with the previous panel (run by
deploy/cutover/cutover-it.sh in a disposable Rocky Linux 9 container; never on a server).

The stand-in: the old panel's database in MySQL (the importer's fixture), its configuration
(ispmgr.conf, ihttpd.conf), its web server on <ip>:1500 with its own certificate (a small HTTPS
server that answers "old panel"), its cron jobs in root's crontab, its nginx include for ACME
challenges, and mgrctl. systemd is replaced by a stand-in that starts the units AnvisPanel ships
from their own ExecStart, User and EnvironmentFile lines.
"""
import hashlib, json, os, socket, subprocess, sys, time

CUT = "/deploy/cutover/anvis-cutover"
MGR = "/usr/local/mgr5"
HOST = "isp.example.test"
STAFF_PW = "Cut over 1 test"
fails = 0


def check(name, cond, detail=""):
    global fails
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{str(detail)[-1500:]}]"), flush=True)
    fails += 0 if cond else 1


def sh(*a, **kw):
    return subprocess.run(a, capture_output=True, text=True, **kw)


def cut(*a, **env):
    return sh(CUT, *a, env={**os.environ, "ANVIS_IMPORT_ARGS": "-quota-mount=", "ANVIS_CUTOVER_WAIT": "15", **env})


def digest(path):
    return hashlib.sha256(open(path, "rb").read()).hexdigest() if os.path.exists(path) else None


IP = socket.gethostbyname(socket.gethostname())

SYSTEMCTL = r'''#!/usr/bin/env python3
# a stand-in for systemd in the test container
import os, shlex, signal, subprocess, sys, time
S = "/run/fake-systemd"; os.makedirs(S, exist_ok=True)
MGR = "/usr/local/mgr5"
def unit(name):
    if name == "ihttpd.service":
        return {"cmd": ["python3", "/fake-ihttpd.py"], "user": None, "env": {}}
    path = "/etc/systemd/system/" + name
    if not os.path.exists(path):
        sys.exit("Unit %s not found." % name)
    u = {"user": None, "env": {}}
    for line in open(path):
        k, _, v = line.strip().partition("=")
        if k == "EnvironmentFile":
            for l in open(v):
                l = l.strip()
                if l and not l.startswith("#") and "=" in l:
                    a, b = l.split("=", 1); u["env"][a] = b
        elif k == "ExecStart":
            u["exec"] = v
        elif k == "User":
            u["user"] = v
        elif k in ("RuntimeDirectory", "StateDirectory", "RuntimeDirectoryMode", "StateDirectoryMode"):
            u[k] = v
    words = []
    for w in shlex.split(u["exec"]):
        if w.startswith("$") and not w.startswith("${"):
            words += u["env"].get(w[1:], "").split()
        else:
            words.append(w)
    u["cmd"] = words
    # as systemd makes them: owned by the unit's user, with the unit's mode (default 0755)
    import pwd
    for kind, base in (("RuntimeDirectory", "/run/"), ("StateDirectory", "/var/lib/")):
        if kind in u:
            d = base + u[kind]; os.makedirs(d, exist_ok=True)
            pw = pwd.getpwnam(u["user"] or "root"); os.chown(d, pw.pw_uid, pw.pw_gid)
            os.chmod(d, int(u.get(kind + "Mode", "0755"), 8))
    return u
def pidfile(n): return f"{S}/{n}.pid"
def alive(n):
    try:
        pid = int(open(pidfile(n)).read()); os.kill(pid, 0); return pid
    except (OSError, ValueError):
        return None
def stop(n):
    pid = alive(n)
    if pid:
        try: os.killpg(pid, signal.SIGTERM)
        except ProcessLookupError: pass
        for _ in range(100):
            if not alive(n): break
            time.sleep(0.1)
    if os.path.exists(pidfile(n)): os.remove(pidfile(n))
def start(n):
    if alive(n): return
    u = unit(n)
    cmd = u["cmd"] if not u["user"] else ["setpriv", "--reuid", u["user"], "--regid", u["user"], "--init-groups"] + u["cmd"]
    log = open(f"/var/log/{n}.log", "a")
    p = subprocess.Popen(cmd, env={"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", **u["env"]}, stdout=log, stderr=log,
                         start_new_session=True, cwd="/")
    open(pidfile(n), "w").write(str(p.pid))
    time.sleep(0.3)
    if p.poll() is not None:
        os.remove(pidfile(n)); sys.exit(f"{n}: exited with {p.returncode}")
cmd, names = sys.argv[1], [a if "." in a else a + ".service" for a in sys.argv[2:] if not a.startswith("-")]
if cmd == "daemon-reload": sys.exit(0)
rc = 0
for n in names:
    if n == "nginx.service":
        if cmd in ("reload", "restart"): rc |= subprocess.call(["nginx", "-s", "reload"])
        elif cmd == "start": rc |= subprocess.call(["nginx"])
        continue
    if cmd in ("stop", "restart"): stop(n)
    if cmd in ("start", "restart"): start(n)
    if cmd == "enable": open(f"{S}/{n}.enabled", "w").close()
    if cmd == "disable" and os.path.exists(f"{S}/{n}.enabled"): os.remove(f"{S}/{n}.enabled")
    if cmd == "is-enabled":
        e = os.path.exists(f"{S}/{n}.enabled"); print("enabled" if e else "disabled"); rc |= 0 if e else 1
    if cmd == "is-active":
        a = alive(n); print("active" if a else "inactive"); rc |= 0 if a else 3
sys.exit(rc)
'''

FAKE_IHTTPD = f'''import http.server, ssl
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(b"old panel")
    do_POST = do_GET
    def log_message(self, *a): pass
s = http.server.ThreadingHTTPServer(("{IP}", 1500), H)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain("{MGR}/etc/ihttpd_lets.crt", "{MGR}/etc/ihttpd_lets.key")
s.socket = ctx.wrap_socket(s.socket, server_side=True)
s.serve_forever()
'''

CRONTAB = f"""MAILTO=""
0 3 * * *\t{MGR}/sbin/cron-core sbin/mgrctl -m core deletearchivelogs >/dev/null 2>&1
* * * * *\t{MGR}/sbin/cron-ispmgr sbin/mgrctl -m ispmgr periodic >/dev/null 2>&1
# a comment of the operator
15 4 * * *\t/usr/local/bin/someone-elses-job
"""

LE_INCLUDE = f"location ^~ /.well-known/acme-challenge/ {{\n\talias {MGR}/www/letsencrypt/;\n}}\n"


def panel(path="/healthz", data=None):
    """GET/POST https://HOST:1500 as a client would reach it (resolved to the old panel's address)"""
    a = ["curl", "-sk", "--max-time", "10", "--resolve", f"{HOST}:1500:{IP}", f"https://{HOST}:1500{path}"]
    for k, v in (data or {}).items():
        a += ["--data-urlencode", f"{k}={v}"]
    return sh(*a).stdout


def setup():
    # the previous panel's database
    sh("/usr/libexec/mysqld", "--initialize-insecure", "--user=mysql")
    subprocess.Popen(["/usr/libexec/mysqld", "--user=mysql"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    for _ in range(120):
        if sh("mysql", "-uroot", "-e", "SELECT 1").returncode == 0:
            break
        time.sleep(0.5)
    sql = open("/ispmgr.sql").read()
    r = sh("mysql", "-uroot", "-e", "CREATE DATABASE ispmgr; CREATE USER ispmgr@localhost IDENTIFIED BY 'Db pw 1';"
           "GRANT SELECT ON ispmgr.* TO ispmgr@localhost;")
    r2 = sh("mysql", "-uroot", "ispmgr", input=sql)
    check("the old panel's database", r.returncode == 0 and r2.returncode == 0, r.stderr + r2.stderr)
    open("/root/.my.cnf", "w").write("[client]\nuser=root\n")
    # its configuration, certificate, web server, cron jobs, nginx include, mgrctl
    os.makedirs(f"{MGR}/etc", exist_ok=True); os.makedirs(f"{MGR}/sbin", exist_ok=True)
    open(f"{MGR}/etc/ispmgr.conf", "w").write("DBHost localhost\nDBUser ispmgr\nDBPassword Db pw 1\nDBName ispmgr\n")
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "90", "-subj", f"/CN={HOST}",
       "-keyout", f"{MGR}/etc/ihttpd_lets.key", "-out", f"{MGR}/etc/ihttpd_lets.crt")
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "90", "-subj", "/CN=manager",
       "-keyout", f"{MGR}/etc/manager.key", "-out", f"{MGR}/etc/manager.crt")
    open(f"{MGR}/etc/ihttpd.conf", "w").write(
        f"listen {{\n\tip {IP}\n\tredirect\n\tsni {{\n\t\tdomain_cert etc/manager.crt\n\t\tdomain_key etc/manager.key\n"
        f"\t\tdomains {IP}\n\t}}\n\tsni {{\n\t\tdomain_cert etc/ihttpd_lets.crt\n\t\tdomain_key etc/ihttpd_lets.key\n"
        f"\t\tdomains {HOST}\n\t}}\n}}\n")
    open(f"{MGR}/sbin/mgrctl", "w").write("#!/bin/sh\necho \"$@\" >> /var/log/mgrctl.calls\n")
    os.chmod(f"{MGR}/sbin/mgrctl", 0o755)
    open("/fake-ihttpd.py", "w").write(FAKE_IHTTPD)
    open("/usr/local/bin/systemctl", "w").write(SYSTEMCTL); os.chmod("/usr/local/bin/systemctl", 0o755)
    sh("crontab", "-", input=CRONTAB)
    os.makedirs("/etc/nginx/vhosts-includes", exist_ok=True)
    open("/etc/nginx/vhosts-includes/letsencrypt.conf", "w").write(LE_INCLUDE)
    os.makedirs("/var/www", exist_ok=True)
    sh("systemctl", "enable", "ihttpd"); sh("systemctl", "start", "ihttpd")
    check("nginx starts", sh("nginx").returncode == 0)
    check("the old panel answers on its address", panel("/") == "old panel", panel("/"))


setup()
before = {p: digest(p) for p in ("/var/spool/cron/root", "/etc/nginx/vhosts-includes/letsencrypt.conf")}
key = open("/work/pubkey").read().strip()

# ---- install ----------------------------------------------------------------------------
r = cut("install", "/work/rel")
check("install refuses a release the project's key did not sign", r.returncode != 0 and "signature" in r.stderr, r.stdout + r.stderr)
check("  nothing installed", not os.path.exists("/usr/sbin/anvisd"))
os.makedirs("/tmp/tampered", exist_ok=True)
sh("sh", "-c", "cp /work/rel/* /tmp/tampered/ && printf x >> /tmp/tampered/anvis-0.0.1-linux-amd64.tar.gz")
r = cut("install", "/tmp/tampered", "-pubkey", key)
check("install refuses an archive changed after signing", r.returncode != 0 and not os.path.exists("/usr/sbin/anvisd"), r.stdout + r.stderr)
r = cut("install", "/work/rel", "-pubkey", key)
check("install", r.returncode == 0, r.stdout + r.stderr)
check("  the programs", sh("/usr/sbin/anvisd", "-version").stdout.strip() == "anvisd 0.0.1")
env = open("/etc/anvis/anvisd.env").read()
check("  anvisd's configuration names the server's address", f"ANVIS_SITE_IP={IP}\n" in env, env)
st = os.stat("/etc/anvis/anvisd.env")
check("  readable by root and the panel only", oct(st.st_mode & 0o777) == "0o640", oct(st.st_mode))
check("  the units verify", sh("systemd-analyze", "verify", "/etc/systemd/system/anvisd.service",
                               "/etc/systemd/system/anvis-agent.service").returncode == 0,
      sh("systemd-analyze", "verify", "/etc/systemd/system/anvisd.service", "/etc/systemd/system/anvis-agent.service").stderr)
check("  nothing started", sh("systemctl", "is-active", "anvisd").returncode != 0 and panel("/") == "old panel")
# a test node: no Let's Encrypt, quotas or enforcement here
open("/etc/anvis/anvisd.env", "a").write("ANVIS_ACME_DIRECTORY=off\nANVIS_QUOTA_MOUNT=off\nANVIS_GUARD=off\n")

r = cut("preflight")
check("preflight", r.returncode == 0, r.stdout + r.stderr)

# ---- rehearse ---------------------------------------------------------------------------
open("/hook.sh", "w").write('#!/bin/sh\ntest -s "$ANVIS_DB" && curl -fs "$ANVIS_URL/healthz" >/dev/null && '
                         'test -n "$ANVIS_USER" && test -n "$ANVIS_PASSWORD" && echo hook-ran > /tmp/hook.out\n')
os.chmod("/hook.sh", 0o755)
r = cut("rehearse", ANVIS_REHEARSE_HOOK="/hook.sh")
check("rehearse", r.returncode == 0 and "rehearsal: all good" in r.stdout, r.stdout + r.stderr)
check("  its hook ran against the scratch panel and database",
      os.path.exists("/tmp/hook.out") and open("/tmp/hook.out").read() == "hook-ran\n")
check("  the import answers through /ispmgr", "func=user lists" in r.stdout, r.stdout)
check("  nothing left behind", not [d for d in os.listdir("/var/tmp") if d.startswith("anvis-rehearsal")]
      and not os.path.exists("/var/lib/anvis/anvis.db") and "16099" not in sh("ss", "-ltn").stdout)
check("  the old panel kept answering", panel("/") == "old panel")

# ---- a switch that cannot finish rolls itself back ------------------------------------------
open("/root/platform.env", "w").write(f"ISPMANAGER_URL=https://{HOST}:1500\nISPMANAGER_USERNAME=billing\n"
                                      f"ISPMANAGER_PASSWORD='{STAFF_PW}'\n")
good_env = open("/etc/anvis/anvisd.env").read()
open("/etc/anvis/anvisd.env", "a").write("ANVIS_SITE_IP=not-an-address\n")
r = cut("switch", "-staff-env", "/root/platform.env")
check("a switch whose panel does not start fails", r.returncode != 0, r.stdout + r.stderr)
check("  and rolls back: the old panel answers", panel("/") == "old panel" and "rolling back" in r.stdout, r.stdout + r.stderr)
check("  not switched", "not switched" in cut("status").stdout)
check("  root's crontab as it was", digest("/var/spool/cron/root") == before["/var/spool/cron/root"])
open("/etc/anvis/anvisd.env", "w").write(good_env)

# ---- switch ---------------------------------------------------------------------------------
r = cut("switch", "-staff-env", "/root/platform.env")
check("switch", r.returncode == 0, r.stdout + r.stderr)
check("  the password is not printed", STAFF_PW not in r.stdout + r.stderr)
h = panel("/healthz")
check("  AnvisPanel answers on the old panel's address", '"version":"0.0.1"' in h.replace(" ", ""), h)
doc = panel("/ispmgr", {"func": "user", "out": "json", "authinfo": f"billing:{STAFF_PW}"})
try:
    names = sorted(e["name"] if isinstance(e["name"], str) else e["name"]["$"] for e in json.loads(doc)["doc"]["elem"])
except (ValueError, KeyError) as e:
    names = [repr(e), doc[:300]]
check("  the platform's account signs in and sees the imported accounts", "uxsaaa1" in names and "uxsaaa" in names, names)
cron = sh("crontab", "-l").stdout
check("  the old panel's cron jobs are off", all(l.startswith("#") for l in cron.splitlines() if MGR in l), cron)
check("  other cron lines untouched", "\n15 4 * * *\t/usr/local/bin/someone-elses-job\n" in cron and "MAILTO" in cron, cron)
check("  the old panel's server is stopped and disabled", sh("systemctl", "is-active", "ihttpd").returncode != 0 and
      sh("systemctl", "is-enabled", "ihttpd").returncode != 0)
check("  mgrctl was told to exit", "-m ispmgr exit" in open("/var/log/mgrctl.calls").read())
check("  challenges come from AnvisPanel's webroot", "/var/lib/anvis/acme-challenge/" in open("/etc/nginx/vhosts-includes/letsencrypt.conf").read())
check("  the certificate copy is root's only", oct(os.stat("/etc/anvis/tls/panel.key").st_mode & 0o777) == "0o600")
r = cut("switch")
check("a second switch is refused", r.returncode != 0 and "already switched" in r.stderr, r.stderr)

# ---- rollback -------------------------------------------------------------------------------
r = cut("rollback")
check("rollback", r.returncode == 0, r.stdout + r.stderr)
check("  the old panel answers again", panel("/") == "old panel", panel("/"))
check("  its server enabled again", sh("systemctl", "is-enabled", "ihttpd").returncode == 0)
check("  root's crontab byte for byte", digest("/var/spool/cron/root") == before["/var/spool/cron/root"], sh("crontab", "-l").stdout)
check("  the nginx include byte for byte", digest("/etc/nginx/vhosts-includes/letsencrypt.conf") == before["/etc/nginx/vhosts-includes/letsencrypt.conf"])
check("  the panel's nginx site is gone, nginx -t passes", not os.path.exists("/etc/nginx/conf.d/anvis-panel.conf")
      and sh("nginx", "-t").returncode == 0)
check("  AnvisPanel stopped", sh("systemctl", "is-active", "anvisd").returncode != 0 and sh("systemctl", "is-active", "anvis-agent").returncode != 0)
check("a second rollback is refused", cut("rollback").returncode != 0)

log = open("/var/log/anvisd.service.log").read() if os.path.exists("/var/log/anvisd.service.log") else ""
errors = [l for l in log.splitlines() if '"level":"ERROR"' in l]
check("anvisd logged no errors", not errors, "\n".join(errors[:5]))
sys.exit(1 if fails else 0)
