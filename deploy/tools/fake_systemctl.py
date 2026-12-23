#!/usr/bin/env python3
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
# the distribution's services the installer starts, as their own commands (they daemonize)
def mysqld():
    if not os.path.isdir("/var/lib/mysql") or not os.listdir("/var/lib/mysql"):
        os.makedirs("/var/lib/mysql", exist_ok=True)
        if os.path.exists("/usr/bin/mariadb-install-db"):
            subprocess.check_call(["mariadb-install-db", "--user=mysql"], stdout=subprocess.DEVNULL)
        else:
            subprocess.check_call(["/usr/libexec/mysqld", "--initialize-insecure", "--user=mysql"], stdout=subprocess.DEVNULL)
    prog = "/usr/libexec/mariadbd" if os.path.exists("/usr/libexec/mariadbd") else "/usr/libexec/mysqld"
    subprocess.Popen([prog, "--user=mysql"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    for _ in range(300):
        if os.path.exists("/var/lib/mysql/mysql.sock"):
            return 0
        time.sleep(0.1)
    return 1
def php_fpm():
    os.makedirs("/run/php-fpm", exist_ok=True)
    return subprocess.call(["php-fpm"])
BUILTIN = {"httpd.service": (lambda: subprocess.call(["httpd"]), lambda: subprocess.call(["httpd", "-k", "graceful"])),
           "php-fpm.service": (php_fpm, None), "mariadb.service": (mysqld, None), "mysqld.service": (mysqld, None),
           "fail2ban.service": (lambda: 0, None)}
argv = sys.argv[1:]
now = "--now" in argv
cmd, names = argv[0], [a if "." in a else a + ".service" for a in argv[1:] if not a.startswith("-")]
if cmd == "daemon-reload": sys.exit(0)
if cmd == "cat":  # a unit the node has: its file, or one of the stand-ins
    sys.exit(0 if all(os.path.exists("/etc/systemd/system/" + n) or os.path.exists("/usr/lib/systemd/system/" + n)
                      or n in BUILTIN or n == "ihttpd.service" for n in names) else 1)
rc = 0
for n in names:
    if n in BUILTIN:
        mark = f"{S}/{n}.running"
        if cmd == "enable": open(f"{S}/{n}.enabled", "w").close()
        if (cmd == "start" or (cmd == "enable" and now)) and not os.path.exists(mark):
            r = BUILTIN[n][0](); rc |= r
            if r == 0: open(mark, "w").close()
        if cmd in ("reload", "restart") and BUILTIN[n][1]: rc |= BUILTIN[n][1]()
        if cmd == "is-active": print("active" if os.path.exists(mark) else "inactive"); rc |= 0 if os.path.exists(mark) else 3
        continue
    if cmd == "enable" and now and n != "nginx.service": start(n)
    if cmd == "enable" and now and n == "nginx.service" and subprocess.call(["pgrep", "-x", "nginx"], stdout=subprocess.DEVNULL) != 0:
        rc |= subprocess.call(["nginx"])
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
