#!/usr/bin/env python3
"""Integration test of the agent's file manager, as root, in a disposable Rocky Linux 9
container (make agent-files-it, CI). Never run on a live server.

Every job runs in a helper whose uid, gid and groups are the account's: the checks here
are that the kernel then keeps the account out of what it may not touch (another
account's files, root's files) even through links planted in its own tree, and that
archives cannot write outside the directory they are unpacked into.
"""
import io, json, os, pwd, socket, stat, subprocess, sys, tarfile, time, zipfile

sys.stdout.reconfigure(line_buffering=True)

SOCK = "/run/anvis/agent.sock"
SPOOL = "/var/lib/anvis/spool"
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


def wait_for(cond, secs=30):
    for _ in range(secs * 10):
        if cond():
            return True
        time.sleep(0.1)
    return False


os.makedirs("/run/anvis", exist_ok=True)
subprocess.run(["groupadd", "-r", "anvisweb"])
subprocess.run(["useradd", "-r", "apache"])
subprocess.run(["useradd", "-r", "anvis"])  # the control plane: owner of the spool
os.makedirs("/var/www", exist_ok=True)
os.makedirs(SPOOL, mode=0o700)
anvis = pwd.getpwnam("anvis")
os.chown(SPOOL, anvis.pw_uid, anvis.pw_gid)
subprocess.Popen(["/usr/sbin/anvis-agent"], stderr=open("/tmp/agent.log", "w"))
check("agent up", wait_for(lambda: os.path.exists(SOCK)))
for n in ("u1", "u2"):
    check(f"account {n}", code(call("account.ensure", name=n)) == "ok")
u1, u2 = pwd.getpwnam("u1"), pwd.getpwnam("u2")
H1, H2 = "/var/www/u1/data", "/var/www/u2/data"

# ---- runs as the account --------------------------------------------------------------
check("mkdir", code(call("file.mkdir", account="u1", path="/www/a.uz")) == "ok")
st = os.stat(f"{H1}/www/a.uz")
check("made by the account, 0755", st.st_uid == u1.pw_uid and st.st_gid == u1.pw_gid
      and stat.S_IMODE(st.st_mode) == 0o755, (st.st_uid, oct(st.st_mode)))
r = call("file.list", account="u1", path="/www")
check("list", code(r) == "ok" and [i["name"] for i in r["result"]["items"]] == ["a.uz"], r)
check("touch: a new empty file", code(call("file.touch", account="u1", path="/www/empty.txt")) == "ok")
st = os.stat(f"{H1}/www/empty.txt")
check("  the account's, 0644, empty", st.st_uid == u1.pw_uid and stat.S_IMODE(st.st_mode) == 0o644 and st.st_size == 0,
      (st.st_uid, oct(st.st_mode), st.st_size))
check("  never over a file that is there", code(call("file.touch", account="u1", path="/www/empty.txt")) == "exists")
os.remove(f"{H1}/www/empty.txt")

# ---- another account's files and root's, even through planted links -------------------
with open(f"{H2}/secret.txt", "w") as f:
    f.write("u2 only")
os.chown(f"{H2}/secret.txt", u2.pw_uid, u2.pw_gid)
os.chmod(f"{H2}/secret.txt", 0o644)  # world-readable, yet behind u2's 0705 home
for link, target in (("u2", H2), ("u2file", f"{H2}/secret.txt"), ("shadow", "/etc/shadow"), ("root", "/root")):
    os.symlink(target, f"{H1}/{link}")
    os.lchown(f"{H1}/{link}", u1.pw_uid, u1.pw_gid)
check("touch through a planted link: refused, nothing made",
      code(call("file.touch", account="u1", path="/root/x.txt")) != "ok" and not os.path.exists("/root/x.txt")
      and code(call("file.touch", account="u1", path="/u2/x.txt")) != "ok" and not os.path.exists(f"{H2}/x.txt"))
r = call("file.list", account="u1", path="/u2")
check("another account's home: refused", code(r) == "refused", r)
r = call("file.download", account="u1", path="/u2file", spool="dl-u2file-0123456789")
check("another account's file through a link: refused", code(r) == "refused", r)
check("  and no spool file left", not os.path.exists(f"{SPOOL}/dl-u2file-0123456789"))
r = call("file.download", account="u1", path="/shadow", spool="dl-shadow-0123456789")
check("/etc/shadow through a link: refused", code(r) == "refused", r)
r = call("file.list", account="u1", path="/root")
check("/root through a link: refused", code(r) == "refused", r)
r = call("file.delete", account="u1", paths=["/u2/secret.txt"])
check("deleting through a link: refused", code(r) == "refused" and os.path.exists(f"{H2}/secret.txt"), r)
r = call("file.upload", account="u1", path="/u2/planted", spool="up-nothing-0123456789")
check("upload without a spool file: not found", code(r) == "not_found", r)
r = call("file.chmod", account="u1", path="/u2file", mode=0o777)
check("chmod of a link: refused", code(r) == "invalid" and stat.S_IMODE(os.stat(f"{H2}/secret.txt").st_mode) == 0o644, r)
r = call("file.delete", account="u1", paths=["/u2", "/shadow", "/u2file", "/root"])
check("deleting the links removes the links only", code(r) == "ok" and os.path.exists(f"{H2}/secret.txt")
      and os.path.exists("/etc/shadow"), r)
for p in ("../../u2/data", "/www/../../.."):
    check(f"path {p!r}: invalid", code(call("file.list", account="u1", path=p)) == "invalid")
check("root's files: refused", code(call("file.list", account="root", path="/")) == "refused")

# ---- download and upload through the control plane's spool -----------------------------
with open(f"{H1}/www/a.uz/index.php", "w") as f:
    f.write("<?php echo 'hi';")
os.chown(f"{H1}/www/a.uz/index.php", u1.pw_uid, u1.pw_gid)
r = call("file.download", account="u1", path="/www/a.uz/index.php", spool="dl-index-0123456789")
st = os.stat(f"{SPOOL}/dl-index-0123456789")
check("download", code(r) == "ok" and r["result"]["size"] == 16
      and open(f"{SPOOL}/dl-index-0123456789").read() == "<?php echo 'hi';", r)
check("  the spool owner's file, 0600", st.st_uid == anvis.pw_uid and stat.S_IMODE(st.st_mode) == 0o600)
with open(f"{SPOOL}/up-new-0123456789ab", "w") as f:
    f.write("uploaded")
os.chown(f"{SPOOL}/up-new-0123456789ab", anvis.pw_uid, anvis.pw_gid)
r = call("file.upload", account="u1", path="/www/a.uz/new.txt", spool="up-new-0123456789ab")
st = os.stat(f"{H1}/www/a.uz/new.txt")
check("upload", code(r) == "ok" and open(f"{H1}/www/a.uz/new.txt").read() == "uploaded", r)
check("  the account's file, 0644", st.st_uid == u1.pw_uid and stat.S_IMODE(st.st_mode) == 0o644)
check("  the spool file is spent", not os.path.exists(f"{SPOOL}/up-new-0123456789ab"))
with open(f"{SPOOL}/up-root-0123456789ab", "w") as f:
    f.write("root's")
r = call("file.upload", account="u1", path="/www/a.uz/x.txt", spool="up-root-0123456789ab")
check("a spool file the control plane did not make: refused", code(r) == "refused" and not os.path.exists(f"{H1}/www/a.uz/x.txt"), r)

# ---- archives ----------------------------------------------------------------------------
r = call("file.zip", account="u1", paths=["/www/a.uz"], to="/site.zip")
check("zip", code(r) == "ok" and zipfile.is_zipfile(f"{H1}/site.zip"), r)
check("  the account's file", os.stat(f"{H1}/site.zip").st_uid == u1.pw_uid)
r = call("file.extract", account="u1", path="/site.zip", to="/restore")
check("extract a zip", code(r) == "ok" and open(f"{H1}/restore/www/a.uz/new.txt").read() == "uploaded", r)
check("  as the account", os.stat(f"{H1}/restore/www/a.uz/new.txt").st_uid == u1.pw_uid)
open(f"{H1}/restore/www/a.uz/new.txt", "w").write("changed since")
r = call("file.extract", account="u1", path="/site.zip", to="/restore")
check("extracting again overwrites nothing", code(r) == "ok"
      and open(f"{H1}/restore/www/a.uz/new.txt").read() == "changed since", r)

# zip-slip: members that climb out of the target, or are absolute
buf = io.BytesIO()
with zipfile.ZipFile(buf, "w") as z:
    z.writestr("../../u2/data/pwned.txt", "x")
    z.writestr("/tmp/abs-pwned.txt", "x")
    z.writestr("ok.txt", "fine")
open(f"{H1}/evil.zip", "wb").write(buf.getvalue())
os.chown(f"{H1}/evil.zip", u1.pw_uid, u1.pw_gid)
r = call("file.extract", account="u1", path="/evil.zip", to="/evil")
check("zip-slip: nothing outside the target", not os.path.exists(f"{H2}/pwned.txt")
      and not os.path.exists("/var/www/u2/data/pwned.txt") and not os.path.exists("/tmp/abs-pwned.txt"), r)
check("  the rest unpacked", os.path.exists(f"{H1}/evil/ok.txt"), r)

buf = io.BytesIO()
with tarfile.open(fileobj=buf, mode="w:gz") as tf:
    for name in ("../../u2/data/tar-pwned.txt", "fine.txt"):
        data = b"x"
        ti = tarfile.TarInfo(name)
        ti.size = len(data)
        tf.addfile(ti, io.BytesIO(data))
open(f"{H1}/evil.tar.gz", "wb").write(buf.getvalue())
os.chown(f"{H1}/evil.tar.gz", u1.pw_uid, u1.pw_gid)
r = call("file.extract", account="u1", path="/evil.tar.gz", to="/evil-tar")
check("tar with '..': nothing outside the target", not os.path.exists(f"{H2}/tar-pwned.txt")
      and not os.path.exists("/var/www/u2/tar-pwned.txt"), r)
check("  the account is told the archive is at fault, not the server", code(r) == "invalid", r)

# an archive the account cannot read is not unpacked by root on its behalf
r = call("file.extract", account="u1", path="/u2file", to="/x")
check("extract through a missing/foreign path: refused", code(r) != "ok", r)

# ---- the helper itself ------------------------------------------------------------------
out = subprocess.run(["/usr/sbin/anvis-agent", "file-helper"], capture_output=True, text=True,
                     env={"ANVIS_FILE_JOB": json.dumps({"home": H1, "req": {"op": "list", "path": "/"}})})
check("the helper answers one JSON line on stderr", out.returncode == 0 and '"ok":true' in out.stderr, out.stderr)
# started by an account (its own groups) on another account's home: the kernel says no
out = subprocess.run(["setpriv", "--reuid=u1", "--regid=u1", "--init-groups", "/usr/sbin/anvis-agent", "file-helper"],
                     capture_output=True, text=True,
                     env={"ANVIS_FILE_JOB": json.dumps({"home": H2, "req": {"op": "list", "path": "/"}})})
check("the helper has only the rights of whoever runs it", out.returncode == 1 and '"refused"' in out.stderr, out.stderr)

print(f"\n{'OK' if failed == 0 else 'FAILED'}: {failed} failure(s)")
sys.exit(1 if failed else 0)
