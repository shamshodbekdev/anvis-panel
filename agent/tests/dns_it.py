#!/usr/bin/env python3
"""Integration test of the agent's DNS operations against the real PowerDNS (generic
MySQL backend, the schema the package ships) and MySQL 8, as root, in a disposable Rocky
Linux 9 container (make agent-dns-it, CI). Never run on a live server.

The agent writes PowerDNS's database; dig then asks the running PowerDNS what it serves.
"""
import glob, json, os, socket, subprocess, sys, time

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


def code(r):
    return (r.get("error") or {}).get("code")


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


def dig(name, rtype):
    r = sh("dig", "+short", "+norecurse", "@127.0.0.1", "-p", "5300", name, rtype)
    return sorted(l for l in r.stdout.splitlines() if l)


# ---- servers -------------------------------------------------------------------------
sh("/usr/libexec/mysqld", "--initialize-insecure", "--user=mysql")
subprocess.Popen(["/usr/libexec/mysqld", "--user=mysql"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
open("/root/.my.cnf", "w").write("[client]\nuser=root\nsocket=/var/lib/mysql/mysql.sock\n")
os.chmod("/root/.my.cnf", 0o600)
check("mysql up", wait_for(lambda: sh("mysql", "-e", "SELECT 1").returncode == 0, 60))
schema = (glob.glob("/usr/share/doc/pdns-backend-mysql*/schema.mysql.sql") +
          glob.glob("/usr/share/doc/pdns*/schema.mysql.sql"))[0]
sh("mysql", "-e", "CREATE DATABASE powerdns; CREATE USER pdns@localhost IDENTIFIED BY 'pdns-test'; "
   "GRANT ALL ON powerdns.* TO pdns@localhost;")
r = subprocess.run(["mysql", "powerdns"], stdin=open(schema), capture_output=True, text=True)
check("PowerDNS schema loaded", r.returncode == 0, r.stderr)
open("/etc/pdns/pdns.conf", "w").write(
    "launch=gmysql\ngmysql-socket=/var/lib/mysql/mysql.sock\ngmysql-user=pdns\ngmysql-password=pdns-test\n"
    "gmysql-dbname=powerdns\nlocal-address=127.0.0.1\nlocal-port=5300\n"
    # answer from the database on every query: what the agent wrote is what is served
    "cache-ttl=0\nnegquery-cache-ttl=0\nquery-cache-ttl=0\nzone-cache-refresh-interval=0\n"
    "setuid=pdns\nsetgid=pdns\n")
subprocess.Popen(["/usr/sbin/pdns_server", "--daemon=no", "--guardian=no", "--disable-syslog"],
                 stdout=open("/tmp/pdns.log", "w"), stderr=subprocess.STDOUT)
check("PowerDNS up", wait_for(lambda: sh("dig", "+short", "@127.0.0.1", "-p", "5300", "x.invalid", "A").returncode == 0, 30),
      open("/tmp/pdns.log").read()[-500:])

os.makedirs("/run/anvis", exist_ok=True)
subprocess.Popen(["/usr/sbin/anvis-agent"], stderr=open("/tmp/agent.log", "w"))
check("agent up", wait_for(lambda: os.path.exists(SOCK)))

# ---- a zone as the panel makes it ----------------------------------------------------
r = call("dns.zone.create", zone="a-test.uz", primary="ns1.example.net", hostmaster="hostmaster.a-test.uz",
         serial=2026121701, records=[
             {"name": "a-test.uz", "type": "NS", "content": "ns1.example.net"},
             {"name": "a-test.uz", "type": "NS", "content": "ns2.example.net"},
             {"name": "a-test.uz", "type": "A", "content": "203.0.113.7"},
             {"name": "www.a-test.uz", "type": "CNAME", "content": "a-test.uz"},
             {"name": "a-test.uz", "type": "MX", "content": "mail.a-test.uz", "prio": 10},
             {"name": "mail.a-test.uz", "type": "A", "content": "203.0.113.7"},
             {"name": "a-test.uz", "type": "TXT", "content": "\"v=spf1 a mx ~all\""},
             {"name": "a-test.uz", "type": "CAA", "content": "0 issue \"letsencrypt.org\""},
         ])
check("zone created", ok(r), r)
check("served: A", dig("a-test.uz", "A") == ["203.0.113.7"], dig("a-test.uz", "A"))
check("served: MX with its priority", dig("a-test.uz", "MX") == ["10 mail.a-test.uz."], dig("a-test.uz", "MX"))
check("served: TXT", dig("a-test.uz", "TXT") == ['"v=spf1 a mx ~all"'], dig("a-test.uz", "TXT"))
check("served: CNAME", "a-test.uz." in dig("www.a-test.uz", "A"), dig("www.a-test.uz", "A"))
check("served: CAA", dig("a-test.uz", "CAA") == ['0 issue "letsencrypt.org"'], dig("a-test.uz", "CAA"))
soa = dig("a-test.uz", "SOA")
check("served: SOA with the serial", soa and soa[0].split()[2] == "2026121701", soa)
check("a zone is made once", code(call("dns.zone.create", zone="a-test.uz", primary="ns1.example.net",
                                       hostmaster="hostmaster.a-test.uz", serial=1)) == "exists")

recs = call("dns.zone.get", zone="a-test.uz")["result"]["records"]
check("records read back (SOA included)", len(recs) == 9 and any(x["type"] == "SOA" for x in recs), recs)
a = next(x for x in recs if x["type"] == "A" and x["name"] == "a-test.uz")

# ---- changes ----------------------------------------------------------------------------
r = call("dns.record.set", zone="a-test.uz", id=a["id"], record={"name": "a-test.uz", "type": "A", "content": "203.0.113.8", "ttl": 300})
check("record changed", ok(r), r)
check("served: the new address", dig("a-test.uz", "A") == ["203.0.113.8"], dig("a-test.uz", "A"))
check("serial went up", dig("a-test.uz", "SOA")[0].split()[2] == "2026121702", dig("a-test.uz", "SOA"))
r = call("dns.record.set", zone="a-test.uz", record={"name": "_dmarc.a-test.uz", "type": "TXT", "content": "\"v=DMARC1; p=none\""})
check("record added", ok(r) and r["result"]["id"] > 0, r)
check("served: the new record", dig("_dmarc.a-test.uz", "TXT") == ['"v=DMARC1; p=none"'], dig("_dmarc.a-test.uz", "TXT"))
r = call("dns.record.set", zone="a-test.uz", record={"name": "www.a-test.uz", "type": "A", "content": "203.0.113.9"})
check("no record beside a CNAME", code(r) == "exists", r)
r = call("dns.record.set", zone="a-test.uz", record={"name": "evil.other.uz", "type": "A", "content": "203.0.113.9"})
check("no name of another zone", code(r) == "invalid", r)
r = call("dns.record.set", zone="a-test.uz", record={"name": "x.a-test.uz", "type": "TXT", "content": "\"a\"\n\"b\""})
check("no line break in a value", code(r) == "invalid", r)

# a second zone: its records cannot be reached through the first
call("dns.zone.create", zone="b-test.uz", primary="ns1.example.net", hostmaster="hostmaster.b-test.uz", serial=1,
     records=[{"name": "b-test.uz", "type": "A", "content": "203.0.113.20"}])
b = next(x for x in call("dns.zone.get", zone="b-test.uz")["result"]["records"] if x["type"] == "A")
r = call("dns.record.set", zone="a-test.uz", id=b["id"], record={"name": "a-test.uz", "type": "A", "content": "203.0.113.66"})
check("another zone's record is not changed through this one", code(r) == "not_found", r)
r = call("dns.record.delete", zone="a-test.uz", id=b["id"])
check("nor deleted", code(r) == "not_found" and dig("b-test.uz", "A") == ["203.0.113.20"], r)
soa_id = next(x["id"] for x in recs if x["type"] == "SOA")
check("the SOA is not deleted", code(call("dns.record.delete", zone="a-test.uz", id=soa_id)) == "not_found")

r = call("dns.record.delete", zone="a-test.uz", id=a["id"])
check("record deleted", ok(r) and dig("a-test.uz", "A") == [], (r, dig("a-test.uz", "A")))

# ---- removal ------------------------------------------------------------------------------
r = call("dns.zone.remove", zone="a-test.uz")
check("zone removed", ok(r) and r["result"]["removed"] is True, r)
check("no longer served", dig("a-test.uz", "SOA") == [], dig("a-test.uz", "SOA"))
n = sh("mysql", "-NBe", "SELECT COUNT(*) FROM powerdns.records r LEFT JOIN powerdns.domains d ON d.id = r.domain_id WHERE d.id IS NULL").stdout.strip()
check("no records left behind", n == "0", n)
check("the other zone is untouched", dig("b-test.uz", "A") == ["203.0.113.20"])
check("removing again is ok", call("dns.zone.remove", zone="a-test.uz")["result"]["removed"] is False)

print(f"\n{'FAILED' if failed else 'OK'}: {failed} failure(s)")
sys.exit(1 if failed else 0)
