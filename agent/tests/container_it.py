#!/usr/bin/env python3
"""Accounts' containers on a real Docker (container-it.sh): made as the account with the
plan's limits, unable to see each other's files or reach each other over the network,
changed in place, stopped and started, removed with the home kept. Never on a live server."""
import json, os, pwd, signal, socket, subprocess, sys, time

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
# the host's sendmail, stood in: who ran it, with what, and the message
os.makedirs("/tmp/sent", mode=0o1777, exist_ok=True)
os.chmod("/tmp/sent", 0o1777)
with open("/usr/local/bin/sendmail-standin", "w") as f:
    f.write('#!/bin/sh\n{ id -un; echo "$@"; cat; } > "$(mktemp /tmp/sent/m.XXXXXX)"\n')
os.chmod("/usr/local/bin/sendmail-standin", 0o755)
subprocess.Popen(["/usr/sbin/anvis-agent", "--home-base", f"{WORK}/www", "--runtime-image", IMAGE,
                  "--hosting-network", NET, "--hosting-bridge", f"anvit{ID}"[:15], "--account-state", f"{WORK}/state",
                  "--ssh-socket", "/run/anvis/ssh.sock", "--mail-dir", f"{WORK}/mail",
                  "--sendmail", "/usr/local/bin/sendmail-standin"], stderr=open("/tmp/agent.log", "w"))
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
check("  on its named bridge (the firewall's)", net["Options"].get("com.docker.network.bridge.name") == f"anvit{ID}"[:15], net["Options"])

ex = lambda n, cmd: docker("exec", f"anvis-{n}", "bash", "-c", cmd, ok=False)
r = ex(a, "id -u; touch ~/made && ls -n ~/made")
check("inside: the account, its home writable", r.returncode == 0 and r.stdout.split()[0] == str(ua.pw_uid), r.stdout + r.stderr)
check("inside: the other account's home is not there", ex(a, f"ls {WORK}/www/{b}").returncode != 0)
check("inside: the image is read-only", ex(a, "touch /usr/x").returncode != 0)
check("inside: no root", ex(a, "cat /etc/shadow").returncode != 0)
r = ex(a, "grep -c ^processor /proc/cpuinfo; grep -c hypervisor /proc/cpuinfo; nproc; find /sys/devices/virtual/dmi /sys/block -mindepth 1 2>/dev/null | wc -l; touch /sys/block/x 2>/dev/null && echo writable")
check("inside: its own processors, none of the server's hardware", r.stdout.split() == ["1", "0", "1", "0"], r.stdout + r.stderr)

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
r = call("container.ensure", account=a, limits={"cpu": 50, "memory_mb": 512, "nproc": 64})
hc = inspect(f"anvis-{a}")["HostConfig"]
check("limits change in place", r["result"]["action"] == "updated" and hc["Memory"] == 512 << 20 and hc["NanoCpus"] == 500_000_000, (r, hc["Memory"]))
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
ex(a, "mkdir -p ~/logs/apps && echo bot-said-hi > ~/logs/apps/bot.log && ln -sf /root/.bashrc ~/logs/apps/evil.log")
r = call("container.app.log", account=a, name="bot")
check("an app's log, read as the account", r.get("ok") and r["result"]["text"] == "bot-said-hi\n", r)
r = call("container.app.log", account=a, name="evil")
check("  a log linked to root's file shows nothing", r.get("ok") and r["result"]["text"] == "" or code(r) == "failed", r)

# mail: the image's sendmail hands the message to the gate, which sends it as the account
for n in (a, b):
    dst = f"{WORK}/www/{n}/data/sendmail"
    open(dst, "w").write(open("/anvis-sendmail").read())
    os.chmod(dst, 0o755)
sent = lambda: sorted(open(f"/tmp/sent/{m}").read() for m in os.listdir("/tmp/sent"))
r = ex(a, "printf 'Subject: hi\\n\\nbody\\n' | ~/sendmail -t -i -fnoreply@a.uz")
got = sent()
check("mail from a container goes out through the host's sendmail, as the account",
      r.returncode == 0 and len(got) == 1 and got[0] == f"{a}\n-i -t -f noreply@a.uz\nSubject: hi\n\nbody\n",
      (r.returncode, r.stderr, got))
check("  the gate's directory is read-only inside", ex(a, "touch /run/anvis-mail/x").returncode != 0)
r = ex(a, "echo x | ~/sendmail -C /tmp/my.conf someone@a.uz")
check("  options beyond PHP's are refused", r.returncode == 75 and "not allowed" in r.stderr and len(sent()) == 1,
      (r.returncode, r.stderr))
r = ex(b, "printf 'Subject: b\\n\\nb\\n' | ~/sendmail x@b.uz")
check("  the other account's mail is its own", r.returncode == 0 and any(m.startswith(f"{b}\n-i x@b.uz") for m in sent()),
      (r.stderr, sent()))
subprocess.run(["useradd", "-M", "notanaccount"])
# the same client on the host side of the socket
open("/tmp/sendmail-host", "w").write(open("/anvis-sendmail").read().replace("/run/anvis-mail/", f"{WORK}/mail/"))
r = subprocess.run(["runuser", "-u", "notanaccount", "--", "/usr/bin/python3", "/tmp/sendmail-host", "x@b.uz"],
                   input="x\n", capture_output=True, text=True)
check("  a host user who is no account sends nothing", r.returncode == 75 and "not a hosting account" in r.stderr
      and len(sent()) == 2, (r.returncode, r.stderr))

# SSH and SFTP: the host's sshd with the panel's drop-in, the password set in the panel
subprocess.run(["ssh-keygen", "-q", "-A"], check=True)
os.makedirs("/etc/ssh/sshd_config.d", exist_ok=True)
with open("/etc/ssh/sshd_it_config", "w") as f:
    f.write("Port 2222\nListenAddress 127.0.0.1\nHostKey /etc/ssh/ssh_host_ed25519_key\nPasswordAuthentication no\n"
            "KbdInteractiveAuthentication no\nUsePAM yes\nSubsystem sftp /usr/libexec/openssh/sftp-server\n"
            "Include /anvis-ssh.conf\n")
# no audit capability in a test container: the login uid cannot be set
subprocess.run(["sed", "-i", "s/^session\\s*required\\s*pam_loginuid.so/session optional pam_loginuid.so/", "/etc/pam.d/sshd"])
subprocess.run(["/usr/sbin/sshd", "-f", "/etc/ssh/sshd_it_config", "-E", "/tmp/sshd.log"], check=True)
PW = "Ssh-it-pass-7"
hashed = subprocess.run(["openssl", "passwd", "-6", PW], capture_output=True, text=True, check=True).stdout.strip()
for n in (a, b):
    call("account.set_password", name=n, password=PW)
with open("/tmp/askpass", "w") as f:
    f.write(f"#!/bin/sh\necho '{PW}'\n")
os.chmod("/tmp/askpass", 0o755)
SSH_ENV = dict(os.environ, SSH_ASKPASS="/tmp/askpass", SSH_ASKPASS_REQUIRE="force", DISPLAY=":0")
SSH_OPTS = ["-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
            "-o", "PreferredAuthentications=password", "-o", "NumberOfPasswordPrompts=1"]


def ssh(user, *cmd, tty=False, inp=None):
    argv = ["ssh", *SSH_OPTS, "-p", "2222", *(["-tt"] if tty else []), f"{user}@127.0.0.1", *cmd]
    return subprocess.run(argv, capture_output=True, text=True, env=SSH_ENV, input=inp, timeout=60)


r = ssh(a, "id -u")
check("without the SSH group: no password sign-in", r.returncode == 255, (r.returncode, r.stderr))
r = call("ssh.access", account=a, enabled=True)
check("ssh.access", r.get("ok"), r)
r = ssh(a, "id -u; pwd; hostname; whoami; ls /var/www 2>/dev/null; test -e /run/anvis/agent.sock && echo AGENT; true")
out = r.stdout.split()
check("SSH with the password: a session as the account", r.returncode == 0 and out[:2] == [str(ua.pw_uid), f"{WORK}/www/{a}/data"], (r.returncode, r.stdout, r.stderr))
check("  in its own container", len(out) > 3 and out[2] == inspect(f"anvis-{a}")["Config"]["Hostname"], out)
check("  known there by its name", len(out) > 3 and out[3] == a, out)
check("  nothing of the host or the other account", f"{b}" not in r.stdout and "AGENT" not in r.stdout, r.stdout)
r = ssh(a, "exit 7")
check("the command's exit status comes back", r.returncode == 7, r.returncode)
# cron: cronie runs a moved account's jobs as SHELL=/usr/libexec/anvis/cron-shell -c COMMAND
cron = lambda u, c: subprocess.run(["setpriv", f"--reuid={u.pw_uid}", f"--regid={u.pw_gid}", "--clear-groups",
                                    "/usr/libexec/anvis/cron-shell", "-c", c], capture_output=True, text=True, timeout=60)
r = cron(ua, "id -u; hostname; exit 3")
check("a cron job runs in the account's container", r.returncode == 3 and r.stdout.split() == [str(ua.pw_uid), inspect(f"anvis-{a}")["Config"]["Hostname"]],
      (r.returncode, r.stdout, r.stderr))
check("  the cron shell takes only -c COMMAND",
      subprocess.run(["setpriv", f"--reuid={ua.pw_uid}", "/usr/libexec/anvis/cron-shell", "x"], capture_output=True).returncode == 2)
r = ssh(a, tty=True, inp="tty; stty size >/dev/null; echo TTY-$((6*7))\nexit 3\n")
check("an interactive terminal", r.returncode == 3 and "/dev/pts/" in r.stdout and "TTY-42" in r.stdout, (r.returncode, r.stdout[-300:], r.stderr))


def pty_session():
    """ssh on a real terminal: the window size it starts with, and a resize, reach the shell."""
    import fcntl, pty, select, struct, termios
    pid, fd = pty.fork()
    if pid == 0:
        os.execvpe("ssh", ["ssh", *SSH_OPTS, "-p", "2222", "-t", f"{a}@127.0.0.1"], SSH_ENV)
    size = lambda rows, cols: fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
    size(30, 90)
    seen = b""

    def until(word, secs=30):
        nonlocal seen
        end = time.time() + secs
        while time.time() < end and word not in seen:
            if select.select([fd], [], [], 0.5)[0]:
                try:
                    seen += os.read(fd, 4096)
                except OSError:
                    break
        return word in seen

    os.write(fd, b"echo SIZE-$(stty size | tr ' ' x)-END\n")
    first = until(b"SIZE-30x90-END")
    size(41, 123)
    os.kill(pid, signal.SIGWINCH)
    # the new size travels ssh → sshd → ssh-enter → agent → docker: ask until it has arrived
    second = False
    for _ in range(60):
        os.write(fd, b"echo SIZE-$(stty size | tr ' ' x)-END\n")
        if until(b"SIZE-41x123-END", 1):
            second = True
            break
    os.write(fd, b"exit\n")
    until(b"\x00", 5)
    os.waitpid(pid, 0)
    return first, second, seen.decode(errors="replace")[-400:]


first, second, seen = pty_session()
check("a terminal of the client's size", first, seen)
check("  that follows a resized window", second, seen)
with open("/tmp/up.txt", "w") as f:
    f.write("over sftp\n")
# (sftp -b would turn on BatchMode, which allows no password: commands come on stdin)
r = subprocess.run(["sftp", *SSH_OPTS, "-P", "2222", f"{a}@127.0.0.1"], input="put /tmp/up.txt sftp.txt\nls\n",
                   capture_output=True, text=True, env=SSH_ENV, timeout=60)
st = os.stat(f"{WORK}/www/{a}/data/sftp.txt") if os.path.exists(f"{WORK}/www/{a}/data/sftp.txt") else None
check("SFTP into the home, files the account's", r.returncode == 0 and st is not None and st.st_uid == ua.pw_uid, (r.returncode, r.stderr))
r = subprocess.run(["rsync", "-a", "-e", "ssh " + " ".join(SSH_OPTS) + " -p 2222", "/tmp/up.txt", f"{a}@127.0.0.1:rsync.txt"],
                   capture_output=True, text=True, env=SSH_ENV, timeout=60)
check("rsync", r.returncode == 0 and os.path.exists(f"{WORK}/www/{a}/data/rsync.txt"), r.stderr)
r = subprocess.run(["ssh", *SSH_OPTS, "-p", "2222", "-o", "ExitOnForwardFailure=yes", "-W", "127.0.0.1:22", f"{a}@127.0.0.1"],
                   capture_output=True, text=True, env=SSH_ENV, timeout=60, input="")
check("no port forwarding", r.returncode != 0, r.returncode)
# a plain user of the host in the group gets no session
subprocess.run(["useradd", "-m", "-G", "anvis-ssh", "plainuser"], check=True)
subprocess.run(["chpasswd", "-e"], input=f"plainuser:{hashed}\n", text=True, check=True)
r = ssh("plainuser", "id")
check("a host user who is no hosting account is refused", r.returncode == 1 and "not a hosting account" in r.stderr, (r.returncode, r.stderr))
call("container.ensure", account=a, limits=lim, suspended=True)
r = ssh(a, "id")
check("a suspended account gets no session", r.returncode == 1 and "not running" in r.stderr, (r.returncode, r.stderr))
call("container.ensure", account=a, limits=lim)
call("ssh.access", account=a, enabled=False)
r = ssh(a, "id")
check("access taken away", r.returncode == 255, r.returncode)

for n in (a, b):
    check(f"removed {n}", call("container.remove", account=n)["result"]["removed"] is True)
check("the home stays", os.path.exists(f"{WORK}/www/{a}/data/made"))
print(open("/tmp/agent.log").read()[-1500:] if failed else "", end="")
print(open("/tmp/sshd.log").read()[-2500:] if failed and os.path.exists("/tmp/sshd.log") else "", end="")
print(f"OK: {failed} failure(s)")
sys.exit(1 if failed else 0)
