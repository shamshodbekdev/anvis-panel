#!/usr/bin/env python3
"""Integration test of anvis-agent on a real system, as root, in a disposable container.

Run by `make agent-it` (and CI): a Rocky Linux 9 container gets the static agent binary,
the agent is started as root and this script drives it over its socket, checking the
effects with the system's own tools (getent, /etc/shadow, crypt(3), stat).
Never run it on a live server: it creates and deletes accounts.
"""
import json, socket, subprocess, os, sys, time, stat, pwd, crypt
SOCK = "/run/anvis/agent.sock"
def call(op, **a):
    s = socket.socket(socket.AF_UNIX); s.connect(SOCK)
    s.sendall((json.dumps({"id": op, "op": op, "args": a}) + "\n").encode())
    r = json.loads(s.makefile().readline()); s.close(); return r
def check(name, cond, detail=""):
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{detail}]"))
    if not cond: check.failed += 1
check.failed = 0
r = call("ping"); check("ping", r["ok"] and r["result"]["node"] == "local")
r = call("account.ensure", name="uxs1", password="Initial pass 1"); check("ensure creates", r["ok"])
p = pwd.getpwnam("uxs1"); check("home", p.pw_dir == "/var/www/uxs1/data"); check("shell", p.pw_shell == "/bin/bash")
check("gid==uid", p.pw_gid == p.pw_uid)
st = os.stat("/var/www/uxs1"); check("top 0751 root", stat.S_IMODE(st.st_mode) == 0o751 and st.st_uid == 0)
st = os.stat("/var/www/uxs1/data"); check("data 0705 owner", stat.S_IMODE(st.st_mode) == 0o705 and st.st_uid == p.pw_uid)
check("mod-tmp setgid", stat.S_IMODE(os.stat("/var/www/uxs1/data/mod-tmp").st_mode) == 0o2770)
h = open("/etc/shadow").read().split("uxs1:")[1].split(":")[0]; check("sha512 in shadow", h.startswith("$6$"))
check("system crypt agrees", crypt.crypt("Initial pass 1", h) == h)
check("verify ok", call("account.verify_password", name="uxs1", password="Initial pass 1")["result"]["ok"])
check("verify wrong", not call("account.verify_password", name="uxs1", password="nope")["result"]["ok"])
# a legacy md5-crypt hash written by the system tools
legacy = crypt.crypt("Old panel pw", "$1$abcdefgh$")
subprocess.run(["chpasswd", "-e"], input=f"uxs1:{legacy}\n", text=True, check=True)
r = call("account.verify_password", name="uxs1", password="Old panel pw")["result"]; check("legacy md5 verify+flag", r == {"ok": True, "legacy": True})
check("set_password", call("account.set_password", name="uxs1", password="New pass 2")["ok"])
h2 = open("/etc/shadow").read().split("uxs1:")[1].split(":")[0]; check("system crypt agrees with new password", crypt.crypt("New pass 2", h2) == h2)
check("lock", call("account.lock", name="uxs1", kill_processes=True)["ok"])
check("shadow locked", open("/etc/shadow").read().split("uxs1:")[1].startswith("!$6$"))
check("locked cannot verify", not call("account.verify_password", name="uxs1", password="New pass 2")["result"]["ok"])
check("unlock", call("account.unlock", name="uxs1")["ok"])
check("verify after unlock", call("account.verify_password", name="uxs1", password="New pass 2")["result"]["ok"])
check("ensure again idempotent", call("account.ensure", name="uxs1")["result"]["uid"] == p.pw_uid)
# AnvisGuard (observe): the account's processes as /proc counts them
burner = subprocess.Popen(["setpriv", f"--reuid={p.pw_uid}", f"--regid={p.pw_gid}", "--clear-groups", "sh", "-c",
                           "i=0; while [ $i -lt 400000 ]; do i=$((i+1)); done; sleep 30"])
time.sleep(3)
g = call("guard.usage", accounts=["uxs1", "root"])["result"]
u = g["accounts"].get("uxs1", {})
check("guard: the account's process counted", u.get("procs", 0) >= 1, g)
check("guard: its memory and CPU time", u.get("rss_kb", 0) > 0 and u.get("ticks", 0) > 0, u)
check("guard: root is no hosting account", "root" in g["missing"] and "root" not in g["accounts"], g)
check("guard: clock ticks", g["clk_tck"] > 0)
burner.kill(); burner.wait()
r = call("account.ensure", name="root"); check("root refused", r["error"]["code"] == "refused")
r = call("account.delete", name="nobody"); check("system account delete refused", not r["ok"])
open("/var/www/uxs1/data/www/index.html", "w").write("x")
os.makedirs("/srv/outside", exist_ok=True); open("/srv/outside/keep", "w").write("x")
os.symlink("/srv/outside", "/var/www/uxs1/data/www/link")
r = call("account.delete", name="uxs1"); check("delete", r["ok"] and r["result"]["deleted"])
check("user gone", subprocess.run(["id", "uxs1"], capture_output=True).returncode != 0)
check("tree gone", not os.path.exists("/var/www/uxs1"))
check("symlink target kept", os.path.exists("/srv/outside/keep"))
check("delete again ok", call("account.delete", name="uxs1")["result"]["deleted"] is False)
# load: 200 concurrent pings
import concurrent.futures as cf
t = time.time()
with cf.ThreadPoolExecutor(50) as ex: res = list(ex.map(lambda _: call("ping")["ok"], range(2000)))
dt = time.time() - t; check(f"2000 pings x50 threads all ok ({2000/dt:.0f} req/s)", all(res))
sys.exit(1 if check.failed else 0)
