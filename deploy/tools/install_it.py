#!/usr/bin/env python3
"""deploy/install.sh in a fresh Rocky Linux 9 container (install-it.sh). Never on a live server."""
import json, os, re, shutil, ssl, subprocess, sys, urllib.parse, urllib.request

sys.stdout.reconfigure(line_buffering=True)
failed = 0
HOST = "panel.example.test"
KEY = open("/work/pubkey").read().strip()


def check(name, cond, detail=""):
    global failed
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{str(detail)[-1500:]}]"))
    failed += 0 if cond else 1


def sh(*a, **kw):
    return subprocess.run(a, capture_output=True, text=True, **kw)


def install(*extra):
    return sh("bash", "/deploy/install.sh", "--yes", "--hostname", HOST, "--release", "/work/rel", *extra)


# systemd's stand-in, before anything asks for it
open("/usr/local/bin/systemctl", "w").write(open("/deploy/tools/fake_systemctl.py").read())
os.chmod("/usr/local/bin/systemctl", 0o755)

os.makedirs("/usr/local/mgr5")
r = install("--pubkey", KEY)
check("another panel: refused before anything is changed", r.returncode != 0 and "ISPmanager is installed" in r.stderr
      and not os.path.exists("/usr/sbin/anvisd"), r.stderr)
os.rmdir("/usr/local/mgr5")
r = sh("bash", "/deploy/install.sh", "--yes", "--hostname", "not-a-domain", "--release", "/work/rel", "--pubkey", KEY)
check("a host name that is no domain: refused", r.returncode != 0 and "full domain name" in r.stderr, (r.returncode, r.stdout, r.stderr))

r = install()  # the project's own key: the test release is not signed by it
check("a release the key did not sign: refused", r.returncode != 0 and "does not verify" in r.stderr
      and not os.path.exists("/usr/sbin/anvisd"), r.stdout + r.stderr)

r = install("--pubkey", KEY)
check("install", r.returncode == 0 and f"AnvisPanel is ready: https://{HOST}:1455/" in r.stdout, (r.returncode, r.stdout, r.stderr))
check("  the administrator's password kept for root", "/root/anvis-admin-password" in r.stdout and
      oct(os.stat("/root/anvis-admin-password").st_mode & 0o777) == "0o600")

ctx = ssl.create_default_context()
ctx.check_hostname, ctx.verify_mode = False, ssl.CERT_NONE


def get(path, data=None):
    req = urllib.request.Request("https://127.0.0.1:1455" + path, data=urllib.parse.urlencode(data).encode() if data else None)
    with urllib.request.urlopen(req, context=ctx, timeout=10) as resp:
        return resp.read().decode()


check("the panel answers on port 1455 through nginx", "ok" in get("/healthz").lower())
cert = sh("sh", "-c", "openssl s_client -connect 127.0.0.1:1455 </dev/null 2>/dev/null | openssl x509 -noout -ext subjectAltName -enddate")
check("  its certificate names the host, self-signed for a week (so the panel orders a real one)",
      f"DNS:{HOST}" in cert.stdout, cert.stdout + cert.stderr)


def cipher(name):
    """the cipher the panel agrees to when offered only <name> (empty: refused); @SECLEVEL=0
    so that the client's own policy is not what refuses"""
    r = sh("sh", "-c", f"openssl s_client -connect 127.0.0.1:1455 -tls1_2 -cipher '{name}:@SECLEVEL=0' </dev/null 2>/dev/null")
    m = re.search(r"Cipher is (\S+)", r.stdout)
    return "" if not m or m.group(1) == "(NONE)" else m.group(1)


check("  TLS 1.2 with forward secrecy and AEAD", cipher("ECDHE-RSA-AES128-GCM-SHA256") == "ECDHE-RSA-AES128-GCM-SHA256",
      cipher("ECDHE-RSA-AES128-GCM-SHA256"))
check("  never CBC with SHA-1", cipher("ECDHE-RSA-AES128-SHA") == "" and cipher("AES128-SHA") == "",
      cipher("ECDHE-RSA-AES128-SHA") + cipher("AES128-SHA"))
pw = re.search(r"^password (\S+)$", open("/root/anvis-admin-password").read(), re.M).group(1)
auth = json.loads(get("/ispmgr", {"func": "auth", "username": "admin", "password": pw, "out": "json"}))
key = auth.get("doc", {}).get("auth", {}).get("$id") or auth.get("doc", {}).get("auth", {}).get("$")
check("the administrator signs in", bool(key), auth)
urllib.request.urlopen(urllib.request.Request(f"https://127.0.0.1:1455/ispmgr?func=whoami&out=json&auth={key}"),
                       context=ctx, timeout=10).read()
log_ = open("/var/log/nginx/anvis-panel.access.log").read()
check("  the panel's log keeps paths, never their query (the session)", "/ispmgr" in log_ and key not in log_, log_[-400:])


def spoofed_signin(n):
    """a failed sign-in that claims to come from another address each time (X-Real-IP)"""
    req = urllib.request.Request("https://127.0.0.1:1455/ispmgr", headers={"X-Real-IP": f"203.0.113.{n}"},
                                 data=urllib.parse.urlencode({"func": "auth", "out": "json", "username": "spoofer",
                                                              "password": "wrong"}).encode())
    with urllib.request.urlopen(req, context=ctx, timeout=10) as resp:
        return json.loads(resp.read()).get("doc", {}).get("error", {}).get("$object", "")


tries = [spoofed_signin(n) for n in range(1, 8)]
check("  a client's own X-Real-IP is not believed: its failures count for its real address",
      tries[-1] == "throttle", tries)


def direct_signin(n):
    """a local program (not nginx) on anvisd's TCP port, naming another address each time"""
    r = sh("runuser", "-u", "nobody", "--", "curl", "-s", "--max-time", "10", "-H", f"X-Real-IP: 198.51.100.{n}",
           "--data", "func=auth&out=json&username=local-spoofer&password=wrong", "http://127.0.0.1:1600/ispmgr")
    try:
        return json.loads(r.stdout)["doc"]["error"]["$object"]
    except (ValueError, KeyError):
        return r.stdout[:200]


if os.path.isdir("/etc/fail2ban/jail.d"):
    flt = open("/etc/fail2ban/filter.d/anvisd.conf").read()
    rx = re.search(r"^failregex = (.+)$", flt, re.M).group(1).replace("<HOST>", r"(?P<host>[0-9a-f.:]+)")
    line = '{"time":"t","level":"WARN","msg":"sign-in failed","component":"auth","ip":"198.51.100.4","user":"x","check":"password"}'
    m = re.search(rx, line)
    check("  fail2ban's filter finds the address of a failed sign-in", bool(m) and m.group("host") == "198.51.100.4", rx)
    check("  and its jail watches both ports", "port     = 443,1455" in open("/etc/fail2ban/jail.d/92-anvisd.local").read())
tries = [direct_signin(n) for n in range(1, 8)]
check("  a local program on anvisd's TCP port cannot name another address (only nginx's socket is believed)",
      tries[-1] == "throttle", tries)
env_ = open("/etc/anvis/anvisd.env").read()
check("  nginx reaches anvisd on its own socket, as its own user",
      "ANVIS_PROXY_SOCKET=/run/anvisd/http.sock" in env_ and os.path.exists("/run/anvisd/http.sock"), env_)
r = json.loads(get("/ispmgr", {"func": "user.edit", "sok": "ok", "name": "itacc", "passwd": "It-acc-pw-1", "confirm": "It-acc-pw-1",
                               "auth": key, "out": "json"}))
check("an account made through the agent", "error" not in r.get("doc", {}) and sh("id", "itacc").returncode == 0, r)

r = json.loads(get("/ispmgr", {"func": "webdomain.edit", "sok": "ok", "name": "site.example.test", "owner": "itacc",
                               "email": "webmaster@site.example.test", "auth": key, "out": "json"}))
check("a site made", "error" not in r.get("doc", {}) and os.path.exists("/etc/nginx/vhosts/itacc/site.example.test.conf"), r)
site_ip = (re.search(r"^ANVIS_SITE_IP=(\S+)$", open("/etc/anvis/anvisd.env").read(), re.M) or [None, "127.0.0.1"])[1]
sh("curl", "-s", "-o", "/dev/null", "--resolve", f"site.example.test:80:{site_ip}", "http://site.example.test/")
tl = "/var/log/nginx/anvis-traffic.log"
check("  its requests reach the traffic log the panel counts",
      os.path.exists(tl) and any(l.startswith("site.example.test ") for l in open(tl)), open(tl).read() if os.path.exists(tl) else "no log")
lr = sh("logrotate", "-d", "/etc/logrotate.conf")
check("  its logs rotate daily (logrotate reads the site's file)", lr.returncode == 0
      and "/var/www/httpd-logs/site.example.test.access.log" in lr.stdout + lr.stderr, (lr.stdout + lr.stderr)[-800:])
check("nginx -t", sh("nginx", "-t").returncode == 0)
listen = sh("ss", "-ltnH").stdout
check("Apache behind nginx on loopback only", "127.0.0.1:8080" in listen and "*:8080" not in listen and "0.0.0.0:8080" not in listen, listen)
check("MySQL/MariaDB running", os.path.exists("/var/lib/mysql/mysql.sock"))
check("panel files: key 0600, settings 0640 root:anvis",
      oct(os.stat("/etc/anvis/tls/panel.key").st_mode & 0o777) == "0o600"
      and oct(os.stat("/etc/anvis/anvisd.env").st_mode & 0o777) == "0o640"
      and shutil.os.stat("/etc/anvis/anvisd.env").st_gid == int(sh("id", "-g", "anvis").stdout))
for u in ("anvisd.service", "anvis-agent.service"):
    check(f"unit {u} as in deploy/systemd", open(f"/etc/systemd/system/{u}").read() == open(f"/deploy/systemd/{u}").read())
drop = open("/deploy/systemd/anvis-restart.conf").read()
check("the servers start again after a failure (drop-ins as in deploy/systemd)",
      all(open(f"/etc/systemd/system/{u}.service.d/anvis-restart.conf").read() == drop for u in ("nginx", "httpd", "php-fpm"))
      and sh("systemd-analyze", "verify", "/usr/lib/systemd/system/nginx.service").returncode == 0,
      sh("systemd-analyze", "verify", "/usr/lib/systemd/system/nginx.service").stderr)

before = open("/root/anvis-admin-password").read()
r = install("--pubkey", KEY)
check("a second run: fine, the administrator kept", r.returncode == 0 and "Administrator:" not in r.stdout
      and open("/root/anvis-admin-password").read() == before, r.stdout + r.stderr)
check("  nginx.conf includes the sites once", open("/etc/nginx/nginx.conf").read().count("include /etc/nginx/vhosts/*/*.conf;") == 1)
check("  still answering", "ok" in get("/healthz").lower())

print(f"install-it: {failed} failure(s)")
sys.exit(1 if failed else 0)
