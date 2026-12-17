#!/usr/bin/env python3
"""anvisctl update, backup and restore on a real installation (run by deploy/tools/update-it.sh
in a disposable Rocky Linux 9 container; never on a server).

The releases under /rel are signed with a throw-away key (/rel/pubkey). systemd is replaced by
a small stand-in for `systemctl start|stop|restart` of the two units; anvisd and anvis-agent
are the real programs of each release, run as they are on a server (the panel as "anvis").
"""
import json, os, pwd, subprocess, sys, time, urllib.parse, urllib.request

ENV = "/etc/anvis/anvisd.env"
PW = "Update test 1"
fails = 0


def check(name, cond, detail=""):
    global fails
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{detail}]"), flush=True)
    fails += 0 if cond else 1


def sh(*a, **kw):
    return subprocess.run(a, capture_output=True, text=True, **kw)


SYSTEMCTL = r'''#!/usr/bin/env python3
# a stand-in for systemctl in the test container: start, stop, restart of the panel's units
import os, signal, subprocess, sys, time
UNITS = {
    "anvis-agent.service": ["/usr/sbin/anvis-agent", "--allow-uid", "{uid}", "--socket-gid", "{gid}",
                            "--default-ip", "0.0.0.0", "--backend-ip", "127.0.0.1"],
    "anvisd.service": ["runuser", "-u", "anvis", "--", "/usr/sbin/anvisd"],
}
def pidfile(u): return "/run/fake-systemd/" + u + ".pid"
def stop(u):
    try:
        pid = int(open(pidfile(u)).read())
    except OSError:
        return
    try:
        os.killpg(pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    for _ in range(100):
        try:
            os.killpg(pid, 0); time.sleep(0.1)
        except ProcessLookupError:
            break
    os.remove(pidfile(u))
def start(u):
    env = dict(os.environ)
    for line in open("/etc/anvis/anvisd.env"):
        if "=" in line and not line.startswith("#"):
            k, v = line.strip().split("=", 1); env[k] = v
    log = open("/var/log/" + u + ".log", "a")
    p = subprocess.Popen(UNITS[u], env=env, stdout=log, stderr=log, start_new_session=True)
    os.makedirs("/run/fake-systemd", exist_ok=True)
    open(pidfile(u), "w").write(str(p.pid))
    time.sleep(0.5)
cmd, units = sys.argv[1], sys.argv[2:]
for u in units:
    if u not in UNITS:
        sys.exit("unknown unit " + u)
    if cmd in ("stop", "restart"): stop(u)
    if cmd in ("start", "restart"): start(u)
'''


def api(func, **params):
    data = urllib.parse.urlencode({"func": func, "out": "json", "authinfo": "admin:" + PW, **params}).encode()
    with urllib.request.urlopen("http://127.0.0.1:1600/ispmgr", data, timeout=10) as r:
        return json.load(r)["doc"]


def health():
    try:
        with urllib.request.urlopen("http://127.0.0.1:1600/healthz", timeout=5) as r:
            return json.load(r).get("version")
    except OSError:
        return None


def presets():
    return {e["name"]["$"] if isinstance(e["name"], dict) else e["name"] for e in api("preset").get("elem", [])}


def anvisctl(*a):
    return sh("/usr/sbin/anvisctl", *a)


def update(rel, *extra):
    return anvisctl("update", "-url", f"http://127.0.0.1:8000/{rel}/", *extra)


def backups():
    d = "/var/lib/anvis/backups"
    return sorted(os.listdir(d)) if os.path.isdir(d) else []


# ---- an installation of 0.0.1, as the installer leaves one -----------------------------
key = open("/rel/pubkey").read().strip()
sh("groupadd", "-r", "anvisweb"); sh("useradd", "-r", "-M", "-s", "/sbin/nologin", "anvis")
anvis = pwd.getpwnam("anvis")
for d, owner, mode in (("/etc/anvis", 0, 0o755), ("/var/lib/anvis", anvis.pw_uid, 0o750), ("/run/anvis", 0, 0o750), ("/var/www", 0, 0o755)):
    os.makedirs(d, exist_ok=True); os.chown(d, owner, anvis.pw_gid if d == "/run/anvis" else owner); os.chmod(d, mode)
open(ENV, "w").write("ANVIS_DB=/var/lib/anvis/anvis.db\nANVIS_LISTEN=127.0.0.1:1600\nANVIS_AGENT_SOCKET=/run/anvis/agent.sock\n"
                     "ANVIS_QUOTA_MOUNT=off\nANVIS_ACME_DIRECTORY=off\nANVIS_GUARD=off\nANVIS_SPOOL=/var/lib/anvis/spool\n")
open("/usr/local/bin/systemctl", "w").write(SYSTEMCTL.replace("{uid}", str(anvis.pw_uid)).replace("{gid}", str(anvis.pw_gid)))
os.chmod("/usr/local/bin/systemctl", 0o755)
sh("tar", "-xzf", "/rel/0.0.1/anvis-0.0.1-linux-amd64.tar.gz", "-C", "/usr/sbin")
sh("runuser", "-u", "anvis", "--", "/usr/sbin/anvisd", "staff", "set", "admin", "-db", "/var/lib/anvis/anvis.db", input=PW + "\n")
sh("systemctl", "start", "anvis-agent.service", "anvisd.service")
server = subprocess.Popen(["python3", "-m", "http.server", "--bind", "127.0.0.1", "--directory", "/rel", "8000"],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
for _ in range(50):
    if health():
        break
    time.sleep(0.2)
check("0.0.1 installed and answering", health() == "0.0.1", health())
api("preset.edit", sok="ok", name="keepme", level="16", limit_quota="1024")
check("  the panel holds data", "keepme" in presets())

# ---- updates ------------------------------------------------------------------------
r = update("0.0.2", "-check", "-pubkey", key)
check("-check tells, changes nothing", "update available: 0.0.1 -> 0.0.2" in r.stdout and health() == "0.0.1", r.stdout + r.stderr)
r = update("0.0.2")
check("a release signed with another key is refused (the built-in key)", r.returncode != 0 and "signature" in r.stderr, r.stderr)
r = update("tampered", "-pubkey", key)
check("a list changed after signing is refused", r.returncode != 0 and "signature" in r.stderr and health() == "0.0.1", r.stderr)
check("  nothing was started: no backup", backups() == [], backups())

r = update("0.0.2", "-pubkey", key)
check("update 0.0.1 -> 0.0.2", r.returncode == 0 and health() == "0.0.2", r.stdout + r.stderr)
check("  the data is kept", "keepme" in presets())
check("  a backup was taken first", len(backups()) == 1 and backups()[0].endswith("-0.0.1.tar.gz"), backups())
check("  the previous programs are kept", all(os.path.exists(f"/usr/sbin/{b}.prev") for b in ("anvisd", "anvisctl", "anvis-agent")))
check("  anvisctl updated itself", anvisctl("version").stdout.strip() == "anvisctl 0.0.2")
r = update("0.0.2", "-pubkey", key)
check("again: up to date", r.returncode == 0 and "up to date" in r.stdout, r.stdout)

r = update("0.0.3", "-pubkey", key)
check("a release that does not start is rolled back", r.returncode != 0 and "rolled back" in r.stderr + r.stdout, r.stdout + r.stderr)
check("  0.0.2 answers again", health() == "0.0.2", health())
check("  its programs are back", sh("/usr/sbin/anvisd", "-version").stdout.strip() == "anvisd 0.0.2")
check("  the data is kept", "keepme" in presets())

# ---- backup and restore ------------------------------------------------------------
r = anvisctl("backup")
path = r.stdout.strip().removeprefix("backup: ")
check("backup", r.returncode == 0 and os.path.isfile(path) and (os.stat(path).st_mode & 0o777) == 0o600, r.stdout + r.stderr)
api("preset.delete", elid="keepme")
check("  (the data then changes)", "keepme" not in presets())
r = anvisctl("restore", path)
check("restore", r.returncode == 0 and health() == "0.0.2", r.stdout + r.stderr)
check("  the data is back", "keepme" in presets())
st = os.stat("/var/lib/anvis/anvis.db")
check("  the database still belongs to the panel's user, 0600",
      st.st_uid == anvis.pw_uid and (st.st_mode & 0o777) == 0o600, (st.st_uid, oct(st.st_mode)))
check("  the replaced database is kept aside", any(n.startswith("anvis.db.pre-restore-") for n in os.listdir("/var/lib/anvis")))
damaged = "/tmp/damaged.tar.gz"
open(damaged, "wb").write(open(path, "rb").read()[:-200])
r = anvisctl("restore", damaged)
check("a damaged backup is refused, the panel untouched", r.returncode != 0 and health() == "0.0.2", r.stderr)

errors = sh("grep", "-c", '"level":"ERROR"', "/var/log/anvisd.service.log").stdout.strip()
check("anvisd logged no errors", errors == "0", sh("grep", '"level":"ERROR"', "/var/log/anvisd.service.log").stdout[:400])
server.terminate()
sys.exit(1 if fails else 0)
