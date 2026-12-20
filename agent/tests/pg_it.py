#!/usr/bin/env python3
"""PostgreSQL databases and roles through the agent, against a real PostgreSQL, as root in a
disposable Rocky Linux 9 container (make agent-pg-it, CI). Never run on a live server.

The roles log in over the local socket with their password (SCRAM), as the accounts'
containers do: each reaches only its own databases."""
import base64, hashlib, hmac, json, os, socket, subprocess, sys, time

sys.stdout.reconfigure(line_buffering=True)
SOCK = "/run/anvis/agent.sock"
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


def scram(password, salt=b"0123456789abcdef", iterations=4096):
    """The verifier PostgreSQL stores (RFC 5802/7677), as the panel makes it."""
    salted = hashlib.pbkdf2_hmac("sha256", password.encode(), salt, iterations)
    client_key = hmac.new(salted, b"Client Key", hashlib.sha256).digest()
    stored = hashlib.sha256(client_key).digest()
    server = hmac.new(salted, b"Server Key", hashlib.sha256).digest()
    b = lambda x: base64.b64encode(x).decode()
    return f"SCRAM-SHA-256${iterations}:{b(salt)}${b(stored)}:{b(server)}"


def psql(user, password, db, sql):
    env = dict(os.environ, PGPASSWORD=password)
    return subprocess.run(["psql", "-X", "-q", "-A", "-t", "-h", "/run/postgresql", "-U", user, "-d", db, "-c", sql],
                          capture_output=True, text=True, env=env)


# PostgreSQL as a node has it: the superuser by peer, everyone else by password
subprocess.run(["postgresql-setup", "--initdb"], check=True, capture_output=True)
with open("/var/lib/pgsql/data/pg_hba.conf", "w") as f:
    f.write("local all postgres peer\nlocal all all scram-sha-256\n")
os.makedirs("/run/postgresql", exist_ok=True)  # its socket (a container mounts it read-only)
subprocess.run(["chown", "postgres:postgres", "/run/postgresql"], check=True)
subprocess.run(["runuser", "-u", "postgres", "--", "pg_ctl", "-D", "/var/lib/pgsql/data", "-l", "/var/lib/pgsql/it.log", "-w", "start"],
               check=True, capture_output=True)

os.makedirs("/run/anvis", exist_ok=True)
subprocess.run(["groupadd", "-r", "anvisweb"])
subprocess.run(["useradd", "-r", "apache"])
os.makedirs("/var/www", exist_ok=True)
subprocess.Popen(["/usr/sbin/anvis-agent"], stderr=open("/tmp/agent.log", "w"))
for _ in range(100):
    if os.path.exists(SOCK):
        break
    time.sleep(0.1)
for n in ("pga", "pgb"):
    call("account.ensure", name=n)

PA, PB = "Pa-ssw0rd-a", "Pb-ssw0rd-b"
check("a database", code(call("pg.db.create", account="pga", name="pga_app")) == "ok")
check("  not twice", code(call("pg.db.create", account="pga", name="pga_app")) == "exists")
r = call("pg.user.set", account="pga", name="pga_app", hash=scram(PA), grant=["pga_app"], conn_limit=5)
check("a role for it", r.get("ok") and r["result"]["created"], r)
call("pg.db.create", account="pgb", name="pgb_db")
call("pg.user.set", account="pgb", name="pgb_u", hash=scram(PB), grant=["pgb_db"])

r = psql("pga_app", PA, "pga_app", "CREATE TABLE t (x int); INSERT INTO t VALUES (42); SELECT x FROM t;")
check("the role signs in with its password and uses its database", r.returncode == 0 and r.stdout.strip() == "42", r.stderr)
r = psql("pga_app", "wrong", "pga_app", "SELECT 1")
check("  not with another password", r.returncode != 0 and "password authentication failed" in r.stderr, r.stderr)
r = psql("pgb_u", PB, "pga_app", "SELECT 1")
check("another account's role cannot connect to it", r.returncode != 0 and "permission denied" in r.stderr, r.stderr)
r = psql("pgb_u", PB, "postgres", "SELECT 1")
check("  nor to the server's own database", r.returncode != 0, r.stderr)
r = psql("pga_app", PA, "pga_app", "SELECT current_setting('is_superuser'), pg_get_userbyid(datdba) FROM pg_database WHERE datname = 'pga_app'")
check("no superuser; it owns its database", r.stdout.strip() == "off|pga_app", r.stdout + r.stderr)
r = psql("pga_app", PA, "pga_app", "CREATE DATABASE x")
check("  cannot create databases", r.returncode != 0, r.stdout)

# a new password, then suspension
NEW = "New-pass-a1"
call("pg.user.set", account="pga", name="pga_app", hash=scram(NEW, salt=b"another-salt-xyz"), grant=["pga_app"])
check("a new password works", psql("pga_app", NEW, "pga_app", "SELECT 1").returncode == 0)
check("  the old one not", psql("pga_app", PA, "pga_app", "SELECT 1").returncode != 0)
r = call("pg.suspend", account="pga", suspended=True)
check("suspended", r.get("ok") and r["result"]["roles"] == 1, r)
r = psql("pga_app", NEW, "pga_app", "SELECT 1")
check("  a suspended account's role cannot sign in", r.returncode != 0 and "not permitted to log in" in r.stderr, r.stderr)
check("  another account's still can", psql("pgb_u", PB, "pgb_db", "SELECT 1").returncode == 0)
call("pg.suspend", account="pga", suspended=False)
check("resumed", psql("pga_app", NEW, "pga_app", "SELECT x FROM t").stdout.strip() == "42")

r = call("pg.sizes", account="pga")
check("sizes", r.get("ok") and r["result"]["sizes"].get("pga_app", 0) > 0 and "pgb_db" not in r["result"]["sizes"], r)

# a role that owns tables goes; its tables stay, the database goes when asked (even in use)
r = call("pg.user.drop", account="pga", name="pga_app", databases=["pga_app"])
check("the role dropped although it owned tables", r.get("ok"), r)
check("  it cannot sign in", psql("pga_app", NEW, "pga_app", "SELECT 1").returncode != 0)
busy = subprocess.Popen(["psql", "-X", "-q", "-h", "/run/postgresql", "-U", "pgb_u", "-d", "pgb_db", "-c", "SELECT pg_sleep(60)"],
                        env=dict(os.environ, PGPASSWORD=PB), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
r = call("pg.db.drop", account="pgb", name="pgb_db")
check("a database in use dropped", r.get("ok"), r)
busy.wait(30)
check("  its session ended", busy.returncode not in (None, 0), busy.returncode)
check("the other database dropped", call("pg.db.drop", account="pga", name="pga_app").get("ok"))
check("the server's own roles are not the accounts'", code(call("pg.user.drop", account="pga", name="postgres")) == "invalid")

print(open("/tmp/agent.log").read()[-1500:] if failed else "", end="")
print(f"OK: {failed} failure(s)")
sys.exit(1 if failed else 0)
