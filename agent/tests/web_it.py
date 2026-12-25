#!/usr/bin/env python3
"""Integration test of the agent's web operations with real nginx and Apache, as root, in
a disposable Rocky Linux 9 container (make agent-web-it, CI). Never run on a live server.

The agent creates an account, then sites are applied, changed, broken, rolled back and
removed over its socket while curl checks what the servers really answer.
"""
import json, os, socket, subprocess, sys, time
import concurrent.futures as cf

SOCK = "/run/anvis/agent.sock"
failed = 0


def call(op, **a):
    s = socket.socket(socket.AF_UNIX)
    s.connect(SOCK)
    s.sendall((json.dumps({"id": op, "op": op, "args": a}) + "\n").encode())
    r = json.loads(s.makefile().readline())
    s.close()
    return r


def wait_for(cond, secs=30):
    for _ in range(secs * 10):
        if cond():
            return True
        time.sleep(0.1)
    return False


def check(name, cond, detail=""):
    global failed
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{detail}]"))
    failed += 0 if cond else 1


def sh(*argv, **kw):
    return subprocess.run(argv, capture_output=True, text=True, **kw)


def curl(host, path="/", https=False):
    port = 443 if https else 80
    r = sh("curl", "-sk", "-m", "5", "-o", "/tmp/body", "-w", "%{http_code} %{redirect_url}",
           "--resolve", f"{host}:{port}:127.0.0.1", f"{'https' if https else 'http'}://{host}{path}")
    body = open("/tmp/body").read() if os.path.exists("/tmp/body") else ""
    if not r.stdout:
        return f"curl exit {r.returncode}: {r.stderr.strip()}", body
    return r.stdout, body


def site(name, **kw):
    s = {"account": "u1", "name": name, "aliases": ["www." + name], "docroot": "www/" + name,
         "ips": ["127.0.0.1"], "email": "webmaster@" + name, "active": True,
         "backend": {"kind": "php", "version": "74", "handler": "lsapi"},
         "gzip_level": 5, "expires": "7d", "static_ext": ["css", "png"]}
    s.update(kw)
    return s


# ---- node set-up (what the installer does) ----
os.makedirs("/etc/nginx/vhosts-includes", exist_ok=True)
os.makedirs("/usr/share/anvis/disabled", exist_ok=True)
open("/usr/share/anvis/disabled/index.html", "w").write("site disabled")
open("/etc/nginx/vhosts-includes/disabled.conf", "w").write(
    "location /disabled/ {\n\talias /usr/share/anvis/disabled/;\n}\n")
# every site logs its traffic (the installer's files)
open("/etc/nginx/conf.d/anvis-traffic-format.conf", "w").write(
    "log_format anvis_traffic '$server_name $request_length $bytes_sent';\n")
open("/etc/nginx/vhosts-includes/anvis-traffic.conf", "w").write(
    "access_log /var/log/nginx/anvis-traffic.log anvis_traffic;\n")
conf = open("/etc/nginx/nginx.conf").read()
conf = conf.replace("include /etc/nginx/conf.d/*.conf;",
                    "include /etc/nginx/conf.d/*.conf;\n    include /etc/nginx/vhosts/*/*.conf;")
open("/etc/nginx/nginx.conf", "w").write(conf)
sh("sed", "-i", "s/^Listen 80$/Listen 127.0.0.1:8080/", "/etc/httpd/conf/httpd.conf")
open("/etc/httpd/conf.d/zz-anvis.conf", "w").write("IncludeOptional conf/vhosts/*/*.conf\n")
# hosting accounts join this group and so cannot enter each other's data (0705
# <account>:anvisweb); the web servers must NOT be members: they read data as "other"
sh("groupadd", "-r", "anvisweb")
check("nginx starts", sh("nginx").returncode == 0)
check("httpd starts", sh("httpd").returncode == 0)
os.makedirs("/run/anvis", exist_ok=True)
subprocess.Popen(["/usr/sbin/anvis-agent", "--backend-ip", "127.0.0.1", "--default-ip", "127.0.0.1",
                  "--max-in-flight", "64"], stderr=open("/tmp/agent.log", "w"))
for _ in range(50):
    if os.path.exists(SOCK):
        break
    time.sleep(0.1)
check("account", call("account.ensure", name="u1", password="pw for u1 1")["ok"])
check("second account", call("account.ensure", name="u2", password="pw for u2 2")["ok"])

# ---- a PHP site over plain HTTP ----
r = call("web.apply", site=site("a.example.uz"))
check("apply", r.get("ok") and r["result"]["changed"], r)
root = "/var/www/u1/data/www/a.example.uz"
st = os.stat(root)
check("document root owned by the account", st.st_uid == int(sh("id", "-u", "u1").stdout))
lg = os.stat("/var/www/httpd-logs/a.example.uz.access.log")
check("log file 0660 apache:u1", oct(lg.st_mode & 0o777) == "0o660" and lg.st_gid == int(sh("id", "-g", "u1").stdout))
check("log linked into the account's logs",
      os.stat("/var/www/u1/data/logs/a.example.uz.access.log").st_ino == lg.st_ino)
sh("runuser", "-u", "u1", "--", "sh", "-c", f"echo hello from a > {root}/index.html; echo x > {root}/s.css")
code, body = curl("a.example.uz", "/index.html")
check("served through nginx and Apache", code.startswith("200") and "hello from a" in body, code)
code, _ = curl("www.a.example.uz", "/index.html")
check("alias", code.startswith("200"), code)
h = sh("curl", "-sI", "--resolve", "a.example.uz:80:127.0.0.1", "http://a.example.uz/s.css").stdout.lower()
check("static file with cache time", "expires:" in h and "cache-control: max-age=604800" in h, h)
check("apply again is a no-op", call("web.apply", site=site("a.example.uz"))["result"]["changed"] is False)

r = sh("runuser", "-u", "u2", "--", "cat", root + "/index.html")
check("another account cannot read the site's files", r.returncode != 0, r.stdout)

# ---- suspend and resume ----
call("web.apply", site=site("a.example.uz", active=False))
code, body = curl("a.example.uz", "/index.html")
check("disabled page", code.startswith("403") and "site disabled" in body, code + body[:60])
r = call("web.apply", site=site("a.example.uz"))
got = curl("a.example.uz", "/index.html")
check("resumed", got[0].startswith("200"), f"{r} {got[0]} {got[1][:80]}")

# ---- TLS ----
r = call("cert.selfsigned", account="u1", name="a.example.uz", names=["a.example.uz", "www.a.example.uz"])
check("self-signed certificate", r.get("ok") and r["result"]["created"], r)
key = "/var/www/httpd-cert/u1/a.example.uz.key"
check("key 0600 root", oct(os.stat(key).st_mode & 0o777) == "0o600" and os.stat(key).st_uid == 0)
txt = sh("openssl", "x509", "-in", "/var/www/httpd-cert/u1/a.example.uz.crt", "-noout", "-subject", "-ext", "subjectAltName").stdout
check("certificate names", "CN=a.example.uz" in txt.replace(" = ", "=") and "DNS:www.a.example.uz" in txt, txt)
check("existing certificate kept", call("cert.selfsigned", account="u1", name="a.example.uz", names=["a.example.uz"])["result"]["created"] is False)
r = call("web.apply", site=site("a.example.uz", tls={"cert": "a.example.uz", "chain": True},
                                https_redirect=True, hsts=True))
check("apply with TLS (.crt chosen: no chain file)", r.get("ok"), r)
code, body = curl("a.example.uz", "/index.html", https=True)
check("https", code.startswith("200") and "hello from a" in body, code)
check("http redirects", curl("a.example.uz", "/x")[0].startswith("301 https://a.example.uz"))
h = sh("curl", "-skI", "--resolve", "a.example.uz:443:127.0.0.1", "https://a.example.uz/").stdout.lower()
check("hsts header", "strict-transport-security" in h)
r = call("web.apply", site=site("a.example.uz", tls={"cert": "missing", "chain": True}))
check("missing certificate refused", r["error"]["code"] == "not_found", r)

# ---- an issued certificate with its chain (what Let's Encrypt gives) ----
ca = "/tmp/ca"
os.makedirs(ca, exist_ok=True)
def ossl(*a):
    r = sh("openssl", *a)
    assert r.returncode == 0, r.stderr
ossl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=Anvis Test Root",
     "-keyout", f"{ca}/root.key", "-out", f"{ca}/root.crt")
ossl("req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=Anvis Test R1", "-keyout", f"{ca}/int.key", "-out", f"{ca}/int.csr")
open(f"{ca}/ext-ca", "w").write("basicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n")
ossl("x509", "-req", "-in", f"{ca}/int.csr", "-CA", f"{ca}/root.crt", "-CAkey", f"{ca}/root.key", "-CAcreateserial",
     "-days", "2", "-extfile", f"{ca}/ext-ca", "-out", f"{ca}/int.crt")
ossl("req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=a.example.uz", "-keyout", f"{ca}/leaf.key", "-out", f"{ca}/leaf.csr")
open(f"{ca}/ext-leaf", "w").write("subjectAltName=DNS:a.example.uz,DNS:www.a.example.uz\n")
ossl("x509", "-req", "-in", f"{ca}/leaf.csr", "-CA", f"{ca}/int.crt", "-CAkey", f"{ca}/int.key", "-CAcreateserial",
     "-days", "2", "-extfile", f"{ca}/ext-leaf", "-out", f"{ca}/leaf.crt")
leaf, inter, lkey = (open(f"{ca}/{n}").read() for n in ("leaf.crt", "int.crt", "leaf.key"))
r = call("cert.install", account="u1", name="a.example.uz_le1", cert=leaf, chain=inter, key=open(f"{ca}/int.key").read())
check("a key of another certificate refused", r["error"]["code"] == "invalid", r)
r = call("cert.install", account="u1", name="a.example.uz_le1", cert=leaf, chain=inter, key=lkey)
check("issued certificate installed", r.get("ok") and r["result"]["changed"], r)
base = "/var/www/httpd-cert/u1/a.example.uz_le1"
check("files 0600: .crt, .crtca with the chain, .key",
      all(oct(os.stat(base + e).st_mode & 0o777) == "0o600" for e in (".crt", ".crtca", ".key"))
      and open(base + ".crtca").read().count("BEGIN CERTIFICATE") == 2)
r = call("web.apply", site=site("a.example.uz", tls={"cert": "a.example.uz_le1", "chain": True}))
check("site on the issued certificate", r.get("ok"), r)
v = sh("curl", "-s", "-m", "5", "--cacert", f"{ca}/root.crt", "--resolve", "a.example.uz:443:127.0.0.1",
       "-o", "/dev/null", "-w", "%{http_code}", "https://a.example.uz/index.html")
check("served with its chain: verifies against the root alone", v.stdout == "200", v.stdout + v.stderr)

# ---- the panel's own certificate: renewed in place (what anvisd's ACME client does) ----
r = call("panel.cert.info")
check("panel: no certificate before cut-over", r.get("ok") and r["result"]["present"] is False, r)
os.makedirs("/etc/anvis/tls", mode=0o700, exist_ok=True)
ossl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "5", "-subj", "/CN=panel.example.uz",
     "-addext", "subjectAltName=DNS:panel.example.uz", "-keyout", "/etc/anvis/tls/panel.key", "-out", "/etc/anvis/tls/panel.crt")
open("/etc/nginx/conf.d/anvis-panel-it.conf", "w").write(
    "server {\n  listen 127.0.0.1:1455 ssl;\n  server_name panel.example.uz;\n"
    "  ssl_certificate /etc/anvis/tls/panel.crt;\n  ssl_certificate_key /etc/anvis/tls/panel.key;\n"
    "  location / { return 200 \"panel\\n\"; }\n}\n")
sh("nginx", "-s", "reload")
r = call("panel.cert.info", within_days=30)
check("panel: ending in 5 days is due, with its names", r.get("ok") and r["result"] == {"present": True, "due": True, "names": ["panel.example.uz"]}, r)
r = call("panel.cert.info", within_days=3)
check("  not due 3 days ahead", r.get("ok") and r["result"]["due"] is False, r)
ossl("req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=panel.example.uz", "-keyout", f"{ca}/panel.key", "-out", f"{ca}/panel.csr")
open(f"{ca}/ext-panel", "w").write("subjectAltName=DNS:panel.example.uz\n")
ossl("x509", "-req", "-in", f"{ca}/panel.csr", "-CA", f"{ca}/int.crt", "-CAkey", f"{ca}/int.key", "-CAcreateserial",
     "-days", "60", "-extfile", f"{ca}/ext-panel", "-out", f"{ca}/panel.crt")
pcrt, pkey = open(f"{ca}/panel.crt").read(), open(f"{ca}/panel.key").read()
r = call("panel.cert.install", cert=pcrt, chain=inter, key=lkey)
check("panel: a key of another certificate refused", r["error"]["code"] == "invalid", r)
r = call("panel.cert.install", cert=pcrt, chain=inter, key=pkey)
check("panel: the new certificate installed", r.get("ok") and r["result"]["changed"], r)
check("  files 0600, the chain beside it", oct(os.stat("/etc/anvis/tls/panel.key").st_mode & 0o777) == "0o600"
      and open("/etc/anvis/tls/panel.crt").read().count("BEGIN CERTIFICATE") == 2)
def panel_served():
    v = sh("curl", "-s", "-m", "5", "--cacert", f"{ca}/root.crt", "--resolve", "panel.example.uz:1455:127.0.0.1",
           "https://panel.example.uz:1455/")
    return v.stdout == "panel\n"
check("  nginx serves it: verifies against the root", wait_for(panel_served, 10))
r = call("panel.cert.info", within_days=30)
check("  no longer due", r.get("ok") and r["result"]["due"] is False, r)
os.remove("/etc/nginx/conf.d/anvis-panel-it.conf")
sh("nginx", "-s", "reload")

# ---- a configuration the servers refuse is rolled back ----
os.makedirs("/etc/nginx/vhosts-resources/a.example.uz", exist_ok=True)
before = open("/etc/nginx/vhosts/u1/a.example.uz.conf").read()
open("/etc/nginx/vhosts-resources/a.example.uz/broken.conf", "w").write("this is not nginx;\n")
r = call("web.apply", site=site("a.example.uz", expires="1d"))
check("refused by nginx -t", r["error"]["code"] == "failed" and "nginx" in r["error"]["message"], r)
check("previous file restored", open("/etc/nginx/vhosts/u1/a.example.uz.conf").read() == before)
check("site still served", curl("a.example.uz", "/index.html", https=True)[0].startswith("200"))
os.remove("/etc/nginx/vhosts-resources/a.example.uz/broken.conf")

# ---- an application and a static site ----
r = call("web.apply", site=site("app.example.uz", backend={"kind": "app", "socket": 0}, rate_limit=25))
check("app site", r.get("ok") and not os.path.exists("/etc/httpd/conf/vhosts/u1/app.example.uz.conf"), r)
check("rate zones written", "anvis_r25" in open("/etc/nginx/conf.d/anvis-limits.conf").read())
got = curl("app.example.uz")
check("app without its process: 502", got[0].startswith("502"), got[0])
call("web.apply", site=site("st.example.uz", backend={"kind": "static"}))
sh("runuser", "-u", "u1", "--", "sh", "-c", "echo static > /var/www/u1/data/www/st.example.uz/index.html")
got = curl("st.example.uz", "/index.html")
check("static site", got[1].strip() == "static", got)

# ---- many sites at once ----
t = time.time()
with cf.ThreadPoolExecutor(30) as ex:
    res = list(ex.map(lambda i: call("web.apply", site=site(f"m{i}.example.uz", aliases=[]))["ok"], range(30)))
dt = time.time() - t
check(f"30 concurrent sites applied ({dt:.1f}s)", all(res))
check("all of them served", all(curl(f"m{i}.example.uz")[0][:3] in ("200", "403", "404")
                                 for i in range(30)))

# ---- refusals ----
check("system account refused", call("web.apply", site=site("r.example.uz", account="root"))["error"]["code"] == "refused")
check("injection refused", call("web.apply", site=site("x.example.uz; deny all"))["error"]["code"] == "invalid")

# ---- traffic ----
call("web.traffic")  # what the requests above logged is set aside: start afresh
call("web.traffic")
for _ in range(3):
    curl("a.example.uz", "/index.html")
r = call("web.traffic")
check("traffic: the log is set aside, nginx writes a new one", r.get("ok") and r["result"]["pending"]
      and r["result"]["hosts"] == {}, r)
check("  nginx reopened it", wait_for(lambda: os.path.exists("/var/log/nginx/anvis-traffic.log")))
curl("a.example.uz", "/index.html")
r = call("web.traffic")
got = r.get("result", {}).get("hosts", {}).get("a.example.uz", 0)
body = len(curl("a.example.uz", "/index.html")[1])
check(f"  three requests counted on the next call ({got} bytes)", got > 3 * body, r)
r = call("web.traffic")
check("  then the fourth", 0 < r["result"]["hosts"].get("a.example.uz", 0) < got, r)

# ---- log rotation ----
LR = "/etc/logrotate.d/web/a.example.uz"
log = "/var/www/httpd-logs/a.example.uz.access.log"
check("logrotate file for the site", os.path.exists(LR))
size = os.path.getsize(log)
ino = os.stat(log).st_ino
r = sh("logrotate", "-f", "-s", "/tmp/logrotate.state", LR)
check("logrotate rotates it (after nginx's reopens, whoever owns it now)",
      r.returncode == 0 and size > 0 and os.path.getsize(log + ".1") == size, r.stdout + r.stderr)
check("  emptied in place: the same file, still linked from the account's logs",
      os.path.getsize(log) == 0 and os.stat(log).st_ino == ino
      and os.stat("/var/www/u1/data/logs/a.example.uz.access.log").st_ino == ino)
curl("a.example.uz", "/index.html")
check("  nginx keeps writing to it", wait_for(lambda: os.path.getsize(log) > 0, 5))
r = sh("logrotate", "-f", "-s", "/tmp/logrotate.state", LR)
check("  older copies compressed", r.returncode == 0 and os.path.exists(log + ".2.gz"), r.stderr)

# ---- removal ----
r = call("web.remove", account="u1", name="a.example.uz")
check("remove", r.get("ok") and r["result"]["changed"], r)
check("  its logrotate file goes too", not os.path.exists(LR))

# the previous panel's rotation file of a site is replaced by AnvisPanel's when the site is applied
open("/etc/logrotate.d/web/old.example.uz", "w").write("/var/www/httpd-logs/old.example.uz.access.log {\n\tsu u1 u1\n\tdaily\n}\n")
call("web.apply", site=site("old.example.uz", aliases=[]))
lr = open("/etc/logrotate.d/web/old.example.uz").read()
check("a previous panel's rotation file is replaced", "AnvisPanel" in lr and "su u1" not in lr, lr)

print(f"\nweb integration: {'OK' if not failed else str(failed) + ' FAILED'}")
sys.exit(1 if failed else 0)
