#!/usr/bin/env python3
"""Integration test of the agent's mail, FTP and MySQL operations against the real servers
(exim's lookups, Dovecot, proftpd, MySQL 8), as root, in a disposable Rocky Linux 9
container (make agent-mail-it, CI). Never run on a live server.

The servers get small configurations that read the same files the previous panel's
configuration reads, in the same way; the agent writes those files and the servers'
own tools then say whether a password, a mailbox or a database user really works.
"""
import hashlib, json, os, socket, subprocess, sys, time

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


def ok(r):
    return r.get("ok") is True or ("error" not in r and "result" in r)


def check(name, cond, detail=""):
    global failed
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{detail}]"))
    failed += 0 if cond else 1


def sh(*argv, **kw):
    return subprocess.run(argv, capture_output=True, text=True, **kw)


def daemon(*argv):
    """Starts a server that forks into the background (its output must not be a pipe
    we wait on: the daemon keeps it open)."""
    return subprocess.run(argv, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL).returncode


def wait_for(cond, secs=30):
    for _ in range(secs * 10):
        if cond():
            return True
        time.sleep(0.1)
    return False


PW = "Correct-horse-7"

# ---- servers -------------------------------------------------------------------------
# MySQL 8
sh("/usr/libexec/mysqld", "--initialize-insecure", "--user=mysql")
subprocess.Popen(["/usr/libexec/mysqld", "--user=mysql"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
open("/root/.my.cnf", "w").write("[client]\nuser=root\nsocket=/var/lib/mysql/mysql.sock\n")
os.chmod("/root/.my.cnf", 0o600)
check("mysql up", wait_for(lambda: sh("mysql", "-e", "SELECT 1").returncode == 0, 60))

# Dovecot: the same passwd-file the previous panel's configuration reads
os.makedirs("/etc/exim/ssl", exist_ok=True)
open("/etc/dovecot/dovecot.conf", "w").write("""
protocols = imap
ssl = no
disable_plaintext_auth = no
auth_mechanisms = plain login cram-md5
mail_location = maildir:~/.maildir
postmaster_address = postmaster@it.local
passdb {
  driver = passwd-file
  args = scheme=CRYPT username_format=%Lu /etc/dovecot/dovecot.passwd
}
userdb {
  driver = passwd-file
  args = username_format=%Lu /etc/dovecot/dovecot.passwd
}
""")
daemon("dovecot")

# exim: the previous panel's lookups of the map files (domains, passwd, aliases)
open("/etc/exim/it.conf", "w").write("""
domainlist local_domains = lsearch;/etc/exim/domains
primary_hostname = it.local
begin routers
disabled_domains:
  driver = redirect
  condition = ${extract{3}{:}{${lookup{$domain}lsearch{/etc/exim/domains}}}}
  allow_fail = yes
  data = :fail: Domain disabled
  no_more
disabled_users:
  driver = redirect
  condition = ${extract{5}{:}{${lookup{$local_part@$domain}lsearch{/etc/exim/passwd}}}}
  allow_fail = yes
  data = :fail: User disabled
  no_more
aliases:
  driver = redirect
  data = ${extract{1}{:}{${lookup{$local_part@$domain}lsearch{/etc/exim/aliases}}}}
local_users:
  driver = accept
  transport = local_delivery
  condition = ${lookup {$local_part@$domain} lsearch {/etc/exim/passwd} {yes} {no} }
unknown_users:
  driver = redirect
  allow_fail = yes
  data = :fail: Unknown user
  no_more
begin transports
local_delivery:
  driver = appendfile
  directory = ${extract{4}{:}{${lookup{$local_part@$domain}lsearch{/etc/exim/passwd}}}}/.maildir
  maildir_format = true
""")


def route(addr):
    r = sh("exim", "-C", "/etc/exim/it.conf", "-bt", addr)
    return (r.stdout + r.stderr).strip()


# proftpd: the previous panel's AuthUserFile
open("/etc/proftpd.conf", "w").write("""
ServerType standalone
Port 2121
User nobody
Group nobody
DefaultRoot ~
AuthOrder mod_auth_file.c
AuthUserFile /etc/proftpd.passwd
RequireValidShell off
PassivePorts 35000 35010
DelayEngine off
<Limit LOGIN>
  AllowAll
</Limit>
""")

# ---- the agent -----------------------------------------------------------------------
sh("groupadd", "-r", "anvisweb")
sh("useradd", "-r", "apache")
os.makedirs("/run/anvis", exist_ok=True)
os.makedirs("/var/www", exist_ok=True)
subprocess.Popen(["/usr/sbin/anvis-agent"], stderr=open("/tmp/agent.log", "w"))
check("agent up", wait_for(lambda: os.path.exists(SOCK)))
check("account", ok(call("account.ensure", name="u1")))
check("other account", ok(call("account.ensure", name="u2")))

# ---- MySQL ---------------------------------------------------------------------------
native = "*" + hashlib.sha1(hashlib.sha1(PW.encode()).digest()).hexdigest().upper()


def mysql_as(user, db, sql):
    return sh("mysql", "--no-defaults", "-S", "/var/lib/mysql/mysql.sock", "-u", user, f"-p{PW}", db, "-e", sql)


check("db.create", ok(call("db.create", account="u1", name="u1_shop")))
check("db.create twice refused", call("db.create", account="u1", name="u1_shop").get("error", {}).get("code") == "exists")
check("db.user.set new", ok(call("db.user.set", account="u1", name="u1_shop", hash=native, grant=["u1_shop"])))
r = mysql_as("u1_shop", "u1_shop", "CREATE TABLE t (i INT); INSERT INTO t VALUES (1)")
check("user signs in and writes its database", r.returncode == 0, r.stderr)
r = sh("mysql", "-NBe", "SHOW GRANTS FOR 'u1_shop'@'localhost'")
check("grant as the previous panel wrote it", "GRANT ALL PRIVILEGES ON `u1\\\\_shop`.* TO `u1_shop`@`localhost` WITH GRANT OPTION" in r.stdout, r.stdout)
call("db.create", account="u1", name="u1_other")
r = mysql_as("u1_shop", "u1_other", "SELECT 1")
check("no access to a database not granted", r.returncode != 0)
sizes = call("db.sizes", account="u1").get("result", {})
check("db.sizes", "u1_shop" in sizes, sizes)
v = call("db.version").get("result", {}).get("version", "")
check("db.version: the server's own", v.split("-")[0].count(".") == 2 and v[0].isdigit(), v)

r = call("db.suspend", account="u1", suspended=True)
check("db.suspend", ok(r) and r["result"]["users"] == ["u1_shop"], r)
check("suspended user cannot sign in", mysql_as("u1_shop", "u1_shop", "SELECT 1").returncode != 0)
check("password change while suspended", ok(call("db.user.set", account="u1", name="u1_shop", hash=native)))
r = sh("mysql", "-NBe", "SELECT host FROM mysql.user WHERE user='u1_shop'")
check("suspended user is at dsbl_localhost", r.stdout.strip() == "dsbl_localhost", r.stdout)
check("db.resume", ok(call("db.suspend", account="u1", suspended=False)))
check("resumed user signs in", mysql_as("u1_shop", "u1_shop", "SELECT * FROM t").returncode == 0)

# the plan's limits, by MySQL itself
r = call("db.limits", account="u1", limits={"max_user_connections": 2, "max_queries_per_hour": 1000})
check("db.limits", ok(r) and r["result"]["users"] == 1, r)
r = sh("mysql", "-NBe", "SELECT max_user_connections, max_questions, max_updates FROM mysql.user WHERE user='u1_shop'")
check("  set on the user", r.stdout.split() == ["2", "1000", "0"], r.stdout)
held = [subprocess.Popen(["mysql", "--no-defaults", "-S", "/var/lib/mysql/mysql.sock", "-u", "u1_shop", f"-p{PW}", "u1_shop",
                          "-e", "SELECT SLEEP(30)"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) for _ in range(2)]
busy = lambda: sh("mysql", "-NBe", "SELECT COUNT(*) FROM information_schema.processlist WHERE user='u1_shop' AND info LIKE 'SELECT SLEEP%'").stdout.strip() == "2"
check("  two connections held", wait_for(busy))
r = mysql_as("u1_shop", "u1_shop", "SELECT 1")
check("  a third one refused", r.returncode != 0 and "max_user_connections" in r.stderr, r.stderr)
# the watchdog stops the account's long statements, never the server's own
root_sleep = subprocess.Popen(["mysql", "-NBe", "SELECT SLEEP(30)"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
long_enough = lambda: sh("mysql", "-NBe", "SELECT COUNT(*) FROM information_schema.processlist WHERE info LIKE 'SELECT SLEEP%' AND time >= 10").stdout.strip() == "3"
check("  statements running 10 s", wait_for(long_enough, 25))
r = call("db.watchdog", max_seconds=10)
stopped = r.get("result", {}).get("stopped", [])
check("db.watchdog stops the account's two", ok(r) and len(stopped) == 2 and {x["account"] for x in stopped} == {"u1"}, r)
gone = lambda: sh("mysql", "-NBe", "SELECT COUNT(*) FROM information_schema.processlist WHERE user='u1_shop' AND info LIKE 'SELECT SLEEP%'").stdout.strip() == "0"
check("  they end at once (long before their 30 s)", wait_for(gone, 5))
r = sh("mysql", "-NBe", "SELECT COUNT(*) FROM information_schema.processlist WHERE user='root' AND info LIKE 'SELECT SLEEP%'")
check("  the server's own statement runs on", r.stdout.strip() == "1", r.stdout)
root_sleep.kill()
for p in held:
    p.wait(30)
call("db.limits", account="u1", limits={})
r = sh("mysql", "-NBe", "SELECT max_user_connections, max_questions FROM mysql.user WHERE user='u1_shop'")
check("limits lifted", r.stdout.split() == ["0", "0"], r.stdout)

r = call("db.drop", account="u1", name="u1_shop")
check("db.drop", ok(r), r)
r = sh("mysql", "-NBe", "SHOW GRANTS FOR 'u1_shop'@'localhost'")
check("grants taken back", "u1\\\\_shop" not in r.stdout and "USAGE" in r.stdout, r.stdout)
call("db.create", account="u1", name="u1_shop")
check("a new database of the same name is closed to the old user",
      mysql_as("u1_shop", "u1_shop", "SELECT 1").returncode != 0)
r = call("db.release", account="u1")
check("db.release", ok(r) and r["result"]["governor"] is False, r)
check("db.user.drop", ok(call("db.user.drop", account="u1", name="u1_shop")))
check("user gone", sh("mysql", "-NBe", "SELECT COUNT(*) FROM mysql.user WHERE user='u1_shop'").stdout.strip() == "0")
check("other account's name refused", call("db.create", account="u1", name="u2_x").get("error", {}).get("code") == "invalid")

# phpMyAdmin session users: one database, gone when swept, suspended or dropped
sess = "u1_S7FFFFFFF0A0B"
check("db.session.open", ok(call("db.session.open", account="u1", name=sess, hash=native, db="u1_shop")))
check("session user signs in to its database", mysql_as(sess, "u1_shop", "SELECT 1").returncode == 0)
check("session user has no other database", mysql_as(sess, "u1_other", "SELECT 1").returncode != 0)
check("session user cannot grant", mysql_as(sess, "u1_shop", "GRANT SELECT ON u1_shop.* TO 'u1_shop'@'localhost'").returncode != 0)
r = call("db.session.sweep", before=0x7FFFFFFF)
check("not swept before it expires", ok(r) and r["result"]["dropped"] == [], r)
r = call("db.session.sweep", before=0x80000000)
check("swept once expired", ok(r) and r["result"]["dropped"] == [sess], r)
check("swept session cannot sign in", mysql_as(sess, "u1_shop", "SELECT 1").returncode != 0)
call("db.session.open", account="u1", name=sess, hash=native, db="u1_shop")
call("db.suspend", account="u1", suspended=True)
check("account suspension ends sessions",
      sh("mysql", "-NBe", f"SELECT COUNT(*) FROM mysql.user WHERE user='{sess}'").stdout.strip() == "0")
call("db.suspend", account="u1", suspended=False)
call("db.session.open", account="u1", name=sess, hash=native, db="u1_shop")
call("db.drop", account="u1", name="u1_shop")
check("dropping the database ends its sessions",
      sh("mysql", "-NBe", f"SELECT COUNT(*) FROM mysql.user WHERE user='{sess}'").stdout.strip() == "0")
call("db.create", account="u1", name="u1_shop")

# users the previous panel made without the prefix ("legacy")
call("db.create", account="u1", name="u1_legacy")
call("db.create", account="u2", name="u2_x")
sh("mysql", "-e", f"CREATE USER 'bob'@'localhost' IDENTIFIED WITH mysql_native_password AS '{native}'; "
   "GRANT ALL PRIVILEGES ON `u1\\_legacy`.* TO 'bob'@'localhost' WITH GRANT OPTION; "
   f"CREATE USER 'eve'@'localhost' IDENTIFIED WITH mysql_native_password AS '{native}'; "
   "GRANT ALL PRIVILEGES ON `u1\\_legacy`.* TO 'eve'@'localhost'; GRANT SELECT ON `u2\\_x`.* TO 'eve'@'localhost';")
r = call("db.suspend", account="u1", suspended=True)
check("legacy user suspended with its account", ok(r) and "bob" in r["result"]["users"] and "eve" not in r["result"]["users"], r)
check("suspended legacy user cannot sign in", mysql_as("bob", "u1_legacy", "SELECT 1").returncode != 0)
check("another account's user left alone", mysql_as("eve", "u1_legacy", "SELECT 1").returncode == 0)
call("db.suspend", account="u1", suspended=False)
check("legacy user resumed", mysql_as("bob", "u1_legacy", "SELECT 1").returncode == 0)
check("legacy password change", ok(call("db.user.set", account="u1", name="bob", hash=native)))
check("mixed legacy user refused", call("db.user.set", account="u1", name="eve", hash=native).get("error", {}).get("code") == "invalid")
check("legacy user goes with its last database", ok(call("db.drop", account="u1", name="u1_legacy")) and
      sh("mysql", "-NBe", "SELECT COUNT(*) FROM mysql.user WHERE user='bob'").stdout.strip() == "0")
check("then reported gone", call("db.user.drop", account="u1", name="bob").get("error", {}).get("code") == "not_found")
check("eve kept", sh("mysql", "-NBe", "SELECT COUNT(*) FROM mysql.user WHERE user='eve'").stdout.strip() == "1")

# ---- mail ----------------------------------------------------------------------------
cram = sh("doveadm", "pw", "-s", "CRAM-MD5", "-p", PW).stdout.strip()
check("domain", ok(call("mail.domain.set", account="u1", name="x.uz", catchall="/dev/null")))
check("mailbox", ok(call("mail.box.set", account="u1", address="box@x.uz", hash=cram, quota_mb=100,
                         aliases=["sales"], forwards=["ext@example.com"])))
r = sh("doveadm", "auth", "test", "box@x.uz", PW)
check("Dovecot accepts the password", r.returncode == 0, r.stdout + r.stderr)
check("Dovecot refuses a wrong password", sh("doveadm", "auth", "test", "box@x.uz", "wrong").returncode != 0)
r = sh("doveadm", "user", "box@x.uz")
check("Dovecot's home is the mailbox directory", "/var/www/u1/data/email/x.uz/box" in r.stdout, r.stdout + r.stderr)
st = os.stat("/var/www/u1/data/email/x.uz/box")
check("mailbox directory 0751 owned by the account",
      oct(st.st_mode & 0o777) == "0o751" and st.st_uid == int(sh("id", "-u", "u1").stdout), oct(st.st_mode))
r = route("box@x.uz")
check("exim routes the mailbox (and its forward)", "local_delivery" in r and "ext@example.com" in r, r)
check("exim routes the alias", "box@x.uz" in route("sales@x.uz"), route("sales@x.uz"))
check("exim refuses an unknown user", "Unknown user" in route("nobody@x.uz"), route("nobody@x.uz"))

# delivery as the previous panel's exim configuration does it: a router with transport
# dovecot_deliver_pipe, a pipe transport calling the panel's wrapper as the mailbox's account
# (a stand-in here, which runs Dovecot's LDA the same way); then anvis-cutover mail moves it to
# the LDA itself (docs/CUTOVER.md) and mail undo puts it back. exim runs this as its own
# configuration: with -C it gives up root, and the pipe runs as another user.
MGR = "/usr/local/mgr5"
os.makedirs(f"{MGR}/sbin", exist_ok=True)
open(f"{MGR}/sbin/dovecot_lda", "w").write('#!/bin/sh\necho "$LOCAL_PART@$DOMAIN" >> /tmp/wrapper.calls\n'
                                           'exec /usr/libexec/dovecot/dovecot-lda -d "$LOCAL_PART@$DOMAIN"\n')
os.chmod(f"{MGR}/sbin/dovecot_lda", 0o755)
open("/tmp/wrapper.calls", "w").close(); os.chmod("/tmp/wrapper.calls", 0o666)
open("/etc/exim/exim.conf", "w").write(open("/etc/exim/it.conf").read().replace(
    "local_users:\n  driver = accept\n  transport = local_delivery",
    "procmail:\n\tno_verify\n\tdriver = accept\n\ttransport = dovecot_deliver_pipe\n\ttransport_home_directory = "
    "${extract{4}{:}{${lookup{$local_part@$domain}lsearch{/etc/exim/passwd}}}}") + f"""
\tdovecot_deliver_pipe:
\t\tdriver = pipe
\t\tenvironment = "HOME=$home"
\t\tcommand = "{MGR}/sbin/dovecot_lda"
\t\treturn_path_add
\t\tdelivery_date_add
\t\tenvelope_to_add
\t\tcheck_string = "From "
\t\tescape_string = ">From "
\t\tuser = ${{extract{{1}}{{:}}{{${{lookup{{$local_part@$domain}}lsearch{{/etc/exim/passwd}}}}}}}}
\t\tgroup = ${{extract{{2}}{{:}}{{${{lookup{{$local_part@$domain}}lsearch{{/etc/exim/passwd}}}}}}}}
""")
os.chmod("/etc/exim/exim.conf", 0o644)
new = "/var/www/u1/data/email/x.uz/box/.maildir/new"


def deliver(rcpt, subject):
    r = sh("exim", "-odi", "-f", "sender@example.com", rcpt,
           input=f"From: sender@example.com\nTo: {rcpt}\nSubject: {subject}\n\nhello\n")
    got = [open(os.path.join(new, f)).read() for f in os.listdir(new)] if os.path.isdir(new) else []
    return r.returncode == 0 and any(f"Subject: {subject}" in m for m in got), \
        r.stdout + r.stderr + sh("sh", "-c", "tail -n 8 /var/log/exim/*.log 2>&1").stdout


okd, why = deliver("box@x.uz", "through the wrapper")
check("the previous panel's way: delivered through its wrapper", okd and "box@x.uz" in open("/tmp/wrapper.calls").read(), why)
before = open("/etc/exim/exim.conf").read()
cut = lambda *a: sh("/anvis-cutover", "mail", *a, env={**os.environ, "ANVIS_CUTOVER_STATE": "/tmp/cutover-state"})
r = cut()
conf = open("/etc/exim/exim.conf").read()
check("anvis-cutover mail", r.returncode == 0 and f"{MGR}/sbin/dovecot_lda" not in conf
      and 'command = "/usr/libexec/dovecot/dovecot-lda -d $address_data"' in conf
      and "\ttransport = dovecot_deliver_pipe\n\taddress_data = ${lookup{$local_part@$domain}lsearch,ret=key{/etc/exim/passwd}}\n" in conf,
      r.stdout + r.stderr + conf[-900:])
open("/tmp/wrapper.calls", "w").close()
for rcpt, subject in (("box@x.uz", "to the box"), ("sales@x.uz", "to its alias")):
    okd, why = deliver(rcpt, subject)
    check(f"  Dovecot's LDA delivers {subject}", okd, why)
check("  without the wrapper", open("/tmp/wrapper.calls").read() == "")
st = os.stat(new) if os.path.isdir(new) else None
check("  into the mailbox, owned by its account", st is not None and st.st_uid == int(sh("id", "-u", "u1").stdout))
r = cut()
check("  a second run changes nothing", r.returncode == 0 and open("/etc/exim/exim.conf").read() == conf, r.stdout + r.stderr)
r = cut("undo")
check("mail undo: the configuration byte for byte", r.returncode == 0 and open("/etc/exim/exim.conf").read() == before, r.stdout + r.stderr)
okd, why = deliver("box@x.uz", "through the wrapper again")
check("  delivered through the wrapper again", okd and "box@x.uz" in open("/tmp/wrapper.calls").read(), why)
# a configuration exim refuses is never put in place
open("/etc/exim/exim.conf", "w").write(before.replace("begin transports", "begin transports\nbroken line here"))
broken = open("/etc/exim/exim.conf").read()
r = cut()
check("a configuration exim refuses is not installed", r.returncode != 0 and open("/etc/exim/exim.conf").read() == broken, r.stdout + r.stderr)
open("/etc/exim/exim.conf", "w").write(before)

call("mail.box.set", account="u1", address="box@x.uz", hash=cram, quota_mb=100, suspended=True)
check("suspended mailbox cannot sign in", sh("doveadm", "auth", "test", "box@x.uz", PW).returncode != 0)
check("exim refuses a suspended mailbox", "User disabled" in route("box@x.uz"), route("box@x.uz"))
call("mail.box.set", account="u1", address="box@x.uz", hash=cram, quota_mb=100)
call("mail.domain.set", account="u1", name="x.uz", catchall="", suspended=True)
check("exim refuses a suspended domain", "Domain disabled" in route("box@x.uz"), route("box@x.uz"))
call("mail.domain.set", account="u1", name="x.uz", catchall="")

r = call("mail.dkim", name="x.uz")
check("dkim key", ok(r) and r["result"]["txt"].startswith("v=DKIM1; k=rsa; s=email; p=MII"), r)
priv = "/etc/exim/ssl/x.uz.private"
pub = sh("openssl", "pkey", "-in", priv, "-pubout").stdout
b64 = "".join(l for l in pub.splitlines() if not l.startswith("-----"))
check("record matches the key", r["result"]["txt"].endswith("p=" + b64))
check("key is 0600", oct(os.stat(priv).st_mode & 0o777) == "0o600")
txt = open("/etc/exim/ssl/x.uz.txt").read()
check("zone fragment layout", txt.startswith('dkim._domainkey\tIN\tTXT\t( "v=DKIM1; k=rsa; s=email; "\n\t  "p=')
      and txt.endswith('" )  ; ----- DKIM key dkim for x.uz\n'), txt[:80])
check("key kept on a second call", call("mail.dkim", name="x.uz")["result"]["txt"] == r["result"]["txt"])

check("mail.domain.remove", ok(call("mail.domain.remove", account="u1", name="x.uz")))
check("removed mailbox cannot sign in", sh("doveadm", "auth", "test", "box@x.uz", PW).returncode != 0)
check("mail directory removed", not os.path.exists("/var/www/u1/data/email/x.uz"))
check("dkim key removed", not os.path.exists(priv))

# a symlink planted in the mail tree does not lead the agent out of the account
os.symlink("/etc", "/var/www/u1/data/email/evil.uz")
r = call("mail.domain.set", account="u1", name="evil.uz", catchall="")
call("mail.domain.remove", account="u1", name="evil.uz")
check("planted symlink: /etc untouched", os.path.isfile("/etc/passwd") and os.path.isdir("/etc/exim"))

# ---- FTP -----------------------------------------------------------------------------
crypt = sh("openssl", "passwd", "-6", PW).stdout.strip()
check("ftp user", ok(call("ftp.user.set", account="u1", name="ft1", hash=crypt, home="/www")))
os.makedirs("/var/www/u1/data/www/hello", exist_ok=True)
check("proftpd up", daemon("proftpd", "-c", "/etc/proftpd.conf") == 0)
wait_for(lambda: sh("bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/2121").returncode == 0, 15)


def ftp(user, pw):
    return sh("curl", "-s", "-m", "10", "--list-only", f"ftp://{user}:{pw}@127.0.0.1:2121/")


r = ftp("ft1", PW)
check("proftpd accepts the SHA-512 crypt password and roots it in the home",
      r.returncode == 0 and "hello" in r.stdout, r.stdout + r.stderr)
check("proftpd refuses a wrong password", ftp("ft1", "wrong").returncode != 0)
check("another account cannot take the name",
      call("ftp.user.set", account="u2", name="ft1", hash=crypt, home="/").get("error", {}).get("code") == "refused")
call("ftp.user.set", account="u1", name="ft1", hash=crypt, home="/www", suspended=True)
check("suspended FTP user cannot sign in", ftp("ft1", PW).returncode != 0)
call("ftp.user.set", account="u1", name="ft1", hash=crypt, home="/www")
check("resumed FTP user signs in", ftp("ft1", PW).returncode == 0)
call("ftp.user.remove", account="u1", name="ft1")
check("removed FTP user cannot sign in", ftp("ft1", PW).returncode != 0)

print(f"\n{'FAILED' if failed else 'OK'}: {failed} failure(s)")
if failed:
    print(open("/tmp/agent.log").read()[-3000:])
sys.exit(1 if failed else 0)
