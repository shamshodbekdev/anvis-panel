#!/usr/bin/env python3
"""Integration test of the agent's cron operations against the real cronie, as root, in a
disposable Rocky Linux 9 container (make agent-cron-it, CI). Never run on a live server.

cronie ignores a whole crontab when one line of it is wrong, so every schedule the agent
accepts must also pass cronie's own check (crontab -T), and crond must run the jobs of
the file the agent writes as the account.
"""
import json, os, pwd, socket, stat, subprocess, sys, time

sys.stdout.reconfigure(line_buffering=True)

SOCK = "/run/anvis/agent.sock"
SPOOL = "/var/spool/cron"
failed = 0


def call(op, **a):
    s = socket.socket(socket.AF_UNIX)
    s.connect(SOCK)
    s.sendall((json.dumps({"id": op, "op": op, "args": a}) + "\n").encode())
    r = json.loads(s.makefile().readline())
    s.close()
    return r


def check(name, cond, detail=""):
    global failed
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{detail}]"))
    failed += 0 if cond else 1


def sh(*argv, **kw):
    return subprocess.run(argv, capture_output=True, text=True, **kw)


def wait_for(cond, secs=30):
    for _ in range(secs * 10):
        if cond():
            return True
        time.sleep(0.1)
    return False


os.makedirs("/run/anvis", exist_ok=True)
sh("groupadd", "-r", "anvisweb")
sh("useradd", "-r", "apache")
os.makedirs("/var/www", exist_ok=True)
subprocess.Popen(["/usr/sbin/anvis-agent"], stderr=open("/tmp/agent.log", "w"))
check("agent up", wait_for(lambda: os.path.exists(SOCK)))
check("account", call("account.ensure", name="u1").get("ok") is True)
uid = pwd.getpwnam("u1").pw_uid

# ---- every schedule the agent accepts, cronie accepts ---------------------------------
schedules = [
    "* * * * *", "0 0 1 1 0", "59 23 31 12 7", "*/15 0-6,22-23 */2 jan-mar SUN",
    "*/15 * * JAN-Mar *", "1-5/2 * * * *", "1,2,3 4 5 6 sat", "* * * * sun-sat",
    "* * * * 0-7", "* * * jan,feb *", "00 * * * *", "@reboot", "@hourly", "@daily",
    "@weekly", "@monthly", "@yearly", "@annually", "@midnight",
    # refused by the agent (cronie takes some of them; refusing more is safe)
    "5/10 * * * *", "* * * * */0", "1-5/0 * * * *", "60 * * * *", "* 24 * * *",
    "* * 0 * *", "* * * 13 *", "* * * * 8", "5-1 * * * *", "*/ * * * *", "@every",
    "* * * * mon,", ",1 * * * *", "* * * *", "a * * * *",
]
accepted = 0
for s in schedules:
    r = call("cron.set", account="u1", jobs=[{"schedule": s, "command": "true"}])
    if not r.get("ok"):
        check(f"refused cleanly: {s!r}", r["error"]["code"] == "invalid", r)
        continue
    accepted += 1
    t = sh("crontab", "-T", f"{SPOOL}/u1")
    check(f"cronie accepts {s!r}", t.returncode == 0, t.stderr.strip())
check("19 schedules accepted", accepted == 19, accepted)

# a full file: descriptions, a job switched off, a command with odd characters
jobs = [
    {"schedule": "*/5 * * * *", "command": "php -f /var/www/u1/data/www/x.uz/cron.php", "description": "site jobs"},
    {"schedule": "0 3 * * mon-fri", "command": "echo 'a b' \"c\" $HOME 50%% > /dev/null", "active": False},
    {"schedule": "@daily", "command": "true", "description": "Проверка — описание"},
]
r = call("cron.set", account="u1", jobs=jobs)
check("cron.set", r.get("ok") is True and r["result"] == {"jobs": 3, "active": 2}, r)
t = sh("crontab", "-T", f"{SPOOL}/u1")
check("cronie accepts the whole file", t.returncode == 0, t.stderr.strip())
st = os.stat(f"{SPOOL}/u1")
check("root 0600", st.st_uid == 0 and stat.S_IMODE(st.st_mode) == 0o600, oct(st.st_mode))
lst = sh("crontab", "-l", "-u", "u1").stdout
check("crontab -l shows it", "## site jobs\n*/5 * * * *\tphp -f" in lst and "#0 3 * * mon-fri\t" in lst, lst)
r = call("cron.set", account="u1", jobs=[{"schedule": "* * * * *", "command": "a\n* * * * * id"}])
check("a second line refused", r["error"]["code"] == "invalid")
check("file unchanged after a refusal", sh("crontab", "-l", "-u", "u1").stdout == lst)

# ---- crond runs the jobs as the account -----------------------------------------------
out = "/var/www/u1/data/cron-ran"
r = call("cron.set", account="u1", jobs=[
    {"schedule": "@reboot", "command": f"id -u > {out}"},
    {"schedule": "@reboot", "command": f"touch {out}.off", "active": False},
])
check("reboot job", r.get("ok") is True, r)
crond = subprocess.Popen(["/usr/sbin/crond", "-n", "-s"], stdin=subprocess.DEVNULL,
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
ran = wait_for(lambda: os.path.exists(out) and open(out).read().strip() != "", 20)
check("crond ran the job", ran)
check("as the account", ran and open(out).read().strip() == str(uid))
time.sleep(1)
check("a job switched off does not run", not os.path.exists(out + ".off"))
crond.terminate()
crond.wait()

# a suspended account: every job commented out, none runs
os.remove(out)
os.remove("/var/run/cron.reboot") if os.path.exists("/var/run/cron.reboot") else None
r = call("cron.set", account="u1", suspended=True, jobs=[{"schedule": "@reboot", "command": f"id -u > {out}"}])
check("suspended", r.get("ok") is True and r["result"]["active"] == 0, r)
crond = subprocess.Popen(["/usr/sbin/crond", "-n", "-s"], stdin=subprocess.DEVNULL,
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
time.sleep(3)
check("a suspended account's job does not run", not os.path.exists(out))
crond.terminate()
crond.wait()

# ---- removal --------------------------------------------------------------------------
check("cron.remove", call("cron.remove", account="u1").get("ok") is True)
check("file gone", not os.path.exists(f"{SPOOL}/u1"))
check("again is fine", call("cron.remove", account="u1").get("ok") is True)
check("root refused", call("cron.set", account="root", jobs=[])["error"]["code"] == "refused")
before = open("/etc/passwd").read()
os.symlink("/etc/passwd", f"{SPOOL}/u1")
r = call("cron.set", account="u1", jobs=[{"schedule": "* * * * *", "command": "true"}])
check("a planted symlink is not followed", not r.get("ok") and os.path.islink(f"{SPOOL}/u1"), r)
check("/etc/passwd untouched", open("/etc/passwd").read() == before)
os.remove(f"{SPOOL}/u1")

print(f"\n{'OK' if failed == 0 else 'FAILED'}: {failed} failure(s)")
sys.exit(1 if failed else 0)
