#!/usr/bin/env python3
"""Accounts' containers on a real Docker (container-it.sh): made as the account with the
plan's limits, unable to see each other's files or reach each other over the network,
changed in place, stopped and started, removed with the home kept. Never on a live server."""
import json, os, pwd, socket, subprocess, sys, time

sys.stdout.reconfigure(line_buffering=True)
SOCK = "/run/anvis/agent.sock"
ID, WORK, IMAGE, NET = os.environ["IT_ID"], os.environ["WORK"], os.environ["IMAGE"], os.environ["NET"]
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


def code(r):
    return "ok" if r.get("ok") else r["error"]["code"]


def docker(*a, ok=True):
    r = subprocess.run(["docker", *a], capture_output=True, text=True)
    if ok and r.returncode:
        raise SystemExit(f"docker {a}: {r.stderr}")
    return r


def inspect(name):
    return json.loads(docker("inspect", name).stdout)[0]


os.makedirs("/run/anvis", exist_ok=True)
subprocess.run(["groupadd", "-r", "anvisweb"])
subprocess.run(["useradd", "-r", "apache"])
os.makedirs(f"{WORK}/www", exist_ok=True)
subprocess.Popen(["/usr/sbin/anvis-agent", "--home-base", f"{WORK}/www", "--runtime-image", IMAGE,
                  "--hosting-network", NET, "--account-state", f"{WORK}/state"], stderr=open("/tmp/agent.log", "w"))
for _ in range(100):
    if os.path.exists(SOCK):
        break
    time.sleep(0.1)

a, b = f"cit{ID}a", f"cit{ID}b"
lim = {"cpu": 100, "memory_mb": 256, "nproc": 64}
for n in (a, b):
    check(f"account {n}", call("account.ensure", name=n)["ok"])
    r = call("container.ensure", account=n, limits=lim)
    check(f"container for {n}", r.get("ok") and r["result"]["action"] == "created", r)
    # not started again by the daemon should the test stop half-way (container-it.sh removes it)
    docker("update", "--restart", "no", f"anvis-{n}")
ua = pwd.getpwnam(a)
ca, cb = inspect(f"anvis-{a}"), inspect(f"anvis-{b}")
hc = ca["HostConfig"]
check("runs as the account", ca["Config"]["User"] == f"{ua.pw_uid}:{ua.pw_gid}", ca["Config"]["User"])
check("read-only root", hc["ReadonlyRootfs"] is True)
check("no capabilities", hc["CapDrop"] == ["ALL"] and not hc["CapAdd"] and not hc["Privileged"], (hc["CapDrop"], hc["CapAdd"]))
check("no privilege gain", "no-new-privileges" in (hc["SecurityOpt"] or []), hc["SecurityOpt"])
check("limits", hc["Memory"] == 256 << 20 and hc["MemorySwap"] == 256 << 20 and hc["PidsLimit"] == 64
      and hc["NanoCpus"] == 1_000_000_000, (hc["Memory"], hc["PidsLimit"], hc["NanoCpus"]))
check("only its home is mounted", sorted(m["Destination"] for m in ca["Mounts"] if m["RW"]) == [f"{WORK}/www/{a}/data"],
      [m["Destination"] for m in ca["Mounts"]])
check("on the hosting network", list(ca["NetworkSettings"]["Networks"]) == [NET])
net = json.loads(docker("network", "inspect", NET).stdout)[0]
check("  without traffic between containers", net["Options"].get("com.docker.network.bridge.enable_icc") == "false", net["Options"])

ex = lambda n, cmd: docker("exec", f"anvis-{n}", "bash", "-c", cmd, ok=False)
r = ex(a, "id -u; touch ~/made && ls -n ~/made")
check("inside: the account, its home writable", r.returncode == 0 and r.stdout.split()[0] == str(ua.pw_uid), r.stdout + r.stderr)
check("inside: the other account's home is not there", ex(a, f"ls {WORK}/www/{b}").returncode != 0)
check("inside: the image is read-only", ex(a, "touch /usr/x").returncode != 0)
check("inside: no root", ex(a, "cat /etc/shadow").returncode != 0)

# b serves on a port; a cannot reach it, b can reach itself
ex(b, "cd /tmp && (python3 -m http.server 8080 >/dev/null 2>&1 &)")
ip_b = inspect(f"anvis-{b}")["NetworkSettings"]["Networks"][NET]["IPAddress"]
served = False
for _ in range(50):
    if ex(b, "exec 3<>/dev/tcp/127.0.0.1/8080").returncode == 0:
        served = True
        break
    time.sleep(0.2)
check("the other account's server is up", served)
r = ex(a, f"timeout 5 bash -c 'exec 3<>/dev/tcp/{ip_b}/8080'")
check("one account cannot reach another's server", r.returncode != 0, r.returncode)

# limits in place, an IO-free change does not restart it
r = call("container.ensure", account=a, limits={"cpu": 250, "memory_mb": 512, "nproc": 64})
hc = inspect(f"anvis-{a}")["HostConfig"]
check("limits change in place", r["result"]["action"] == "updated" and hc["Memory"] == 512 << 20 and hc["NanoCpus"] == 2_500_000_000, (r, hc["Memory"]))
check("  without a restart", ex(a, "test -f ~/made").returncode == 0 and inspect(f"anvis-{a}")["State"]["Running"])

call("container.ensure", account=a, limits=lim, suspended=True)
check("suspended: stopped", not inspect(f"anvis-{a}")["State"]["Running"])
call("container.ensure", account=a, limits=lim)
check("resumed: running", inspect(f"anvis-{a}")["State"]["Running"])
r = call("container.status", account=a)
check("status", r.get("ok") and r["result"]["running"] and "MemUsage" in r["result"], r)

# what the panel asks the account's container to run (anvis-init in the real image; the stand-in
# image has none, so only the file the container sees is checked here: runtime-it runs anvis-init)
r = call("container.apps", account=a, php=["8.3"], apps=[{"name": "bot", "command": "python3 bot.py", "python": "3.12"}])
check("apps written", r.get("ok") and r["result"]["apps"] == 1, r)
seen = ex(a, "cat /etc/anvis/account/apps.json")
check("the container sees its apps, read-only", '"bot"' in seen.stdout and ex(a, "touch /etc/anvis/account/apps.json").returncode != 0, seen.stderr)
check("the other account does not see them", '"bot"' not in ex(b, "cat /etc/anvis/account/apps.json 2>/dev/null").stdout)
r = call("container.apps", account=a, apps=[{"name": "x", "command": "a", "cwd": "/etc"}])
check("an app outside the home is refused", code(r) == "invalid", r)

for n in (a, b):
    check(f"removed {n}", call("container.remove", account=n)["result"]["removed"] is True)
check("the home stays", os.path.exists(f"{WORK}/www/{a}/data/made"))
print(open("/tmp/agent.log").read()[-2000:] if failed else "", end="")
print(f"OK: {failed} failure(s)")
sys.exit(1 if failed else 0)
