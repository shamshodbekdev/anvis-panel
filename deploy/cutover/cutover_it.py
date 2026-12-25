#!/usr/bin/env python3
"""anvis-cutover against a stand-in of a server with the previous panel (run by
deploy/cutover/cutover-it.sh in a disposable Rocky Linux 9 container; never on a server).

The stand-in: the old panel's database in MySQL (the importer's fixture), its configuration
(ispmgr.conf, ihttpd.conf), its web server on <ip>:1500 with its own certificate (a small HTTPS
server that answers "old panel"), its cron jobs in root's crontab, its nginx include for ACME
challenges, and mgrctl. systemd is replaced by a stand-in that starts the units AnvisPanel ships
from their own ExecStart, User and EnvironmentFile lines.
"""
import hashlib, json, os, shutil, socket, subprocess, sys, time

CUT = "/deploy/cutover/anvis-cutover"
MGR = "/usr/local/mgr5"
HOST = "isp.example.test"
STAFF_PW = "Cut over 1 test"
GUARD_SECRET = "guard-secret-4b1d"
fails = 0


def check(name, cond, detail=""):
    global fails
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{str(detail)[-1500:]}]"), flush=True)
    fails += 0 if cond else 1


def sh(*a, **kw):
    return subprocess.run(a, capture_output=True, text=True, **kw)


def cut(*a, **env):
    return sh(CUT, *a, env={**os.environ, "ANVIS_IMPORT_ARGS": "-quota-mount=", "ANVIS_CUTOVER_WAIT": "15", **env})


def digest(path):
    return hashlib.sha256(open(path, "rb").read()).hexdigest() if os.path.exists(path) else None


IP = socket.gethostbyname(socket.gethostname())

SYSTEMCTL = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "tools", "fake_systemctl.py")).read()

FAKE_IHTTPD = f'''import http.server, ssl
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(b"old panel")
    do_POST = do_GET
    def log_message(self, *a): pass
s = http.server.ThreadingHTTPServer(("{IP}", 1500), H)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain("{MGR}/etc/ihttpd_lets.crt", "{MGR}/etc/ihttpd_lets.key")
s.socket = ctx.wrap_socket(s.socket, server_side=True)
s.serve_forever()
'''

CRONTAB = f"""MAILTO=""
0 3 * * *\t{MGR}/sbin/cron-core sbin/mgrctl -m core deletearchivelogs >/dev/null 2>&1
* * * * *\t{MGR}/sbin/cron-ispmgr sbin/mgrctl -m ispmgr periodic >/dev/null 2>&1
# a comment of the operator
15 4 * * *\t/usr/local/bin/someone-elses-job
"""

LE_INCLUDE = f"location ^~ /.well-known/acme-challenge/ {{\n\talias {MGR}/www/letsencrypt/;\n}}\n"


def panel(path="/healthz", data=None):
    """GET/POST https://HOST:1500 as a client would reach it (resolved to the old panel's address)"""
    a = ["curl", "-sk", "--max-time", "10", "--resolve", f"{HOST}:1500:{IP}", f"https://{HOST}:1500{path}"]
    for k, v in (data or {}).items():
        a += ["--data-urlencode", f"{k}={v}"]
    return sh(*a).stdout


def setup():
    # the previous panel's database
    sh("/usr/libexec/mysqld", "--initialize-insecure", "--user=mysql")
    subprocess.Popen(["/usr/libexec/mysqld", "--user=mysql"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    for _ in range(120):
        if sh("mysql", "-uroot", "-e", "SELECT 1").returncode == 0:
            break
        time.sleep(0.5)
    sql = open("/ispmgr.sql").read()
    r = sh("mysql", "-uroot", "-e", "CREATE DATABASE ispmgr; CREATE USER ispmgr@localhost IDENTIFIED BY 'Db pw 1';"
           "GRANT SELECT ON ispmgr.* TO ispmgr@localhost;")
    r2 = sh("mysql", "-uroot", "ispmgr", input=sql)
    check("the old panel's database", r.returncode == 0 and r2.returncode == 0, r.stderr + r2.stderr)
    open("/root/.my.cnf", "w").write("[client]\nuser=root\n")
    # its configuration, certificate, web server, cron jobs, nginx include, mgrctl
    os.makedirs(f"{MGR}/etc", exist_ok=True); os.makedirs(f"{MGR}/sbin", exist_ok=True)
    open(f"{MGR}/etc/ispmgr.conf", "w").write("DBHost localhost\nDBUser ispmgr\nDBPassword Db pw 1\nDBName ispmgr\n")
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "90", "-subj", f"/CN={HOST}",
       "-keyout", f"{MGR}/etc/ihttpd_lets.key", "-out", f"{MGR}/etc/ihttpd_lets.crt")
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "90", "-subj", "/CN=manager",
       "-keyout", f"{MGR}/etc/manager.key", "-out", f"{MGR}/etc/manager.crt")
    open(f"{MGR}/etc/ihttpd.conf", "w").write(
        f"listen {{\n\tip {IP}\n\tredirect\n\tsni {{\n\t\tdomain_cert etc/manager.crt\n\t\tdomain_key etc/manager.key\n"
        f"\t\tdomains {IP}\n\t}}\n\tsni {{\n\t\tdomain_cert etc/ihttpd_lets.crt\n\t\tdomain_key etc/ihttpd_lets.key\n"
        f"\t\tdomains {HOST}\n\t}}\n}}\n")
    open(f"{MGR}/sbin/mgrctl", "w").write("#!/bin/sh\necho \"$@\" >> /var/log/mgrctl.calls\n")
    # its core, which every mgrctl call starts
    os.makedirs(f"{MGR}/bin", exist_ok=True)
    # (running, it has started an account's app: the app must outlive it)
    # (a real program: the switch finds it by its path)
    shutil.copy(os.path.realpath(sys.executable), f"{MGR}/bin/core")
    os.chmod(f"{MGR}/bin/core", 0o755)
    os.chmod(f"{MGR}/sbin/mgrctl", 0o755)
    open("/fake-ihttpd.py", "w").write(FAKE_IHTTPD)
    open("/usr/local/bin/systemctl", "w").write(SYSTEMCTL); os.chmod("/usr/local/bin/systemctl", 0o755)
    sh("crontab", "-", input=CRONTAB)
    os.makedirs("/etc/nginx/vhosts-includes", exist_ok=True)
    open("/etc/nginx/vhosts-includes/letsencrypt.conf", "w").write(LE_INCLUDE)
    # the previous panel's traffic log, written by every site
    open("/etc/nginx/conf.d/nginx-trafstat-format.conf", "w").write("log_format ispmgr_trafstat '$server_name $request_length $bytes_sent';\n")
    open("/etc/nginx/vhosts-includes/nginx-trafstat-log.conf", "w").write(f"access_log {MGR}/var/nginx.log ispmgr_trafstat;\n")
    # files outside the sites that read the old panel's directory (one holding a secret), and a site that does
    open("/etc/nginx/vhosts-includes/disabled.conf", "w").write(f"location /disabled/ {{\n\talias {MGR}/www/disabled/;\n}}\n")
    open("/etc/nginx/vhosts-includes/guard.conf", "w").write(
        f"location @guard {{\n\tproxy_pass http://unix:{MGR}/tmp/guard.sock;\n\tproxy_set_header X-Guard-Secret {GUARD_SECRET};\n}}\n")
    # its disabled page and Apache's includes, proftpd's transfer log
    os.makedirs(f"{MGR}/www/disabled", exist_ok=True); open(f"{MGR}/www/disabled/index.html", "w").write("old disabled page\n")
    os.makedirs(f"{MGR}/www/letsencrypt", exist_ok=True)
    for name, path, url in (("disabled", f"{MGR}/www/disabled/", "/disabled/"),
                            ("letsencrypt", f"{MGR}/www/letsencrypt/", "/.well-known/acme-challenge/")):
        open(f"/etc/httpd/conf.d/{name}.conf", "w").write(
            f'Alias {url} {path}\n<Directory "{path}">\n\tOrder allow,deny\n\tAllow from all\n\t<IfVersion >= 2.4>\n'
            f'\t\tAllowOverride None\n\t\tRequire all granted\n\t</IfVersion>\n</Directory>\n')
    os.makedirs("/etc/proftpd/conf.d", exist_ok=True)
    open("/etc/proftpd/conf.d/trafflog.conf", "w").write(f"TransferLog\t{MGR}/var/xferlog\n")
    # a site for sites-check (in place before nginx starts: a reload is not instant for every worker)
    os.makedirs("/srv/sc", exist_ok=True); open("/srv/sc/index.html", "w").write("<p>shop</p>\n" * 40)
    open("/etc/nginx/conf.d/zz-sc.conf", "w").write(
        "server {\n\tlisten 127.0.0.1:80;\n\tserver_name sc.example www.sc.example;\n\troot /srv/sc;\n}\n")
    # a site that loads the includes, as every site of the previous panel does
    open("/etc/nginx/conf.d/zz-includes.conf", "w").write(
        "server {\n\tlisten 127.0.0.3:80;\n\tserver_name includes.example;\n\tinclude /etc/nginx/vhosts-includes/*.conf;\n}\n")
    # the panel's own name (public-site.conf), the only server on the address: the default for it
    os.makedirs("/etc/letsencrypt/live/panel.example", exist_ok=True)
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "90", "-subj", "/CN=panel.example",
       "-keyout", "/etc/letsencrypt/live/panel.example/privkey.pem", "-out", "/etc/letsencrypt/live/panel.example/fullchain.pem")
    # (Rocky 9's nginx 1.20 predates "http2 on;")
    tpl = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "public-site.conf")).read().replace("    http2 on;\n", "")
    open("/etc/nginx/conf.d/anvis-public.conf", "w").write(
        tpl.replace("__HOST__", "panel.example").replace("listen __IP__:", "listen 127.0.0.5:"))
    os.makedirs("/etc/nginx/vhosts/uxsaaa", exist_ok=True)
    open("/etc/nginx/vhosts/uxsaaa/x.example.conf", "w").write(f"# {MGR}/www/x\n")
    # one of the previous panel's packages, owning a file outside its directory
    os.makedirs("/root/rpmbuild/SPECS", exist_ok=True)
    open("/root/rpmbuild/SPECS/t.spec", "w").write(
        "Name: ispmanager-pkg-test\nVersion: 1\nRelease: 1\nSummary: t\nLicense: none\nBuildArch: noarch\n"
        "%description\nt\n%install\nmkdir -p %{buildroot}/etc\necho kept > %{buildroot}/etc/ispmanager-test.conf\n"
        "%files\n%config /etc/ispmanager-test.conf\n")
    r = sh("rpmbuild", "-bb", "/root/rpmbuild/SPECS/t.spec")
    r2 = sh("sh", "-c", "rpm -i /root/rpmbuild/RPMS/noarch/ispmanager-pkg-test-1-1.noarch.rpm")
    check("a stand-in package of the old panel", r.returncode == 0 and r2.returncode == 0, r.stderr[-500:] + r2.stderr)
    # a job the account switched off: the previous panel keeps it out of the crontab, in a file of its own
    os.makedirs(f"{MGR}/var/disabledcron", mode=0o700, exist_ok=True)
    open(f"{MGR}/var/disabledcron/uxsaaa1", "w").write('MAILTO=""\n*/10 * * * *\t/usr/bin/php -f queue.php\n')
    os.makedirs("/var/www", exist_ok=True)
    sh("systemctl", "enable", "ihttpd"); sh("systemctl", "start", "ihttpd")
    check("nginx starts", sh("nginx").returncode == 0)
    check("the old panel answers on its address", panel("/") == "old panel", panel("/"))


setup()

# sites-check: what the sites answer is saved, and a site that answers otherwise is named
sc = lambda: sh("curl", "-s", "--resolve", "sc.example:80:127.0.0.1", "http://sc.example/").stdout
until = lambda ok: next((True for _ in range(200) if ok() or time.sleep(0.05)), False)
check("  a site to look at", until(lambda: "shop" in sc()))
r = sh("python3", "/deploy/cutover/sites-check.py", "save", "/root/sites.json")
saved = json.load(open("/root/sites.json"))["sites"] if r.returncode == 0 else []
check("sites-check saves what each site answers", r.returncode == 0 and any(x["name"] == "sc.example" and x["seen"]["http"][0] == "200" for x in saved)
      and oct(os.stat("/root/sites.json").st_mode & 0o777) == "0o600", r.stdout + r.stderr)
r = sh("python3", "/deploy/cutover/sites-check.py", "compare", "/root/sites.json")
check("  the same answers compare equal", r.returncode == 0 and "DIFF" not in r.stdout, r.stdout + r.stderr)
open("/srv/sc/index.html", "w").write("<b>Fatal error</b>: Uncaught Error\n")
r = sh("python3", "/deploy/cutover/sites-check.py", "compare", "/root/sites.json")
check("  a site that changed is named", r.returncode == 1 and "DIFF sc.example" in r.stdout, r.stdout + r.stderr)
open("/srv/sc/index.html", "w").write("<p>shop</p>\n" * 40)

TRAFSTAT = "/etc/nginx/vhosts-includes/nginx-trafstat-log.conf"
MOVED = ("/etc/nginx/vhosts-includes/disabled.conf", "/etc/httpd/conf.d/disabled.conf", "/etc/httpd/conf.d/letsencrypt.conf",
         "/etc/proftpd/conf.d/trafflog.conf")
before = {p: digest(p) for p in ("/var/spool/cron/root", "/etc/nginx/vhosts-includes/letsencrypt.conf", TRAFSTAT) + MOVED}
key = open("/work/pubkey").read().strip()

# ---- install ----------------------------------------------------------------------------
r = cut("install", "/work/rel")
check("install refuses a release the project's key did not sign", r.returncode != 0 and "signature" in r.stderr, r.stdout + r.stderr)
check("  nothing installed", not os.path.exists("/usr/sbin/anvisd"))
os.makedirs("/tmp/tampered", exist_ok=True)
sh("sh", "-c", "cp /work/rel/* /tmp/tampered/ && printf x >> /tmp/tampered/anvis-0.0.1-linux-amd64.tar.gz")
r = cut("install", "/tmp/tampered", "-pubkey", key)
check("install refuses an archive changed after signing", r.returncode != 0 and not os.path.exists("/usr/sbin/anvisd"), r.stdout + r.stderr)
r = cut("install", "/work/rel", "-pubkey", key)
check("install", r.returncode == 0, r.stdout + r.stderr)
check("  the agent counts the traffic log the old panel's nginx writes",
      f"--traffic-log {MGR}/var/nginx.log" in open("/etc/anvis/agent.env").read(), open("/etc/anvis/agent.env").read())
check("  the programs", sh("/usr/sbin/anvisd", "-version").stdout.strip() == "anvisd 0.0.1")
# an earlier release's install wrote agent.env before these flags existed
full = open("/etc/anvis/agent.env").read()
old = full.replace(" --ssh-socket /run/anvis/ssh.sock", "").replace(" --mail-dir /run/anvis-mail", "").replace(f" --traffic-log {MGR}/var/nginx.log", "")
open("/etc/anvis/agent.env", "w").write(old.replace("--backend-ip 127.0.0.1", "--backend-ip 127.0.0.1 --max-in-flight 7"))
r = cut("install", "/work/rel", "-pubkey", key)
cur = open("/etc/anvis/agent.env").read()
check("install again: an earlier agent.env gets the flags added since, the rest kept",
      r.returncode == 0 and cur.count("--ssh-socket /run/anvis/ssh.sock") == 1 and cur.count("--mail-dir /run/anvis-mail") == 1
      and cur.count(f"--traffic-log {MGR}/var/nginx.log") == 1
      and "--max-in-flight 7" in cur, r.stdout + r.stderr + cur)
r = cut("install", "/work/rel", "-pubkey", key)
check("  and once more: nothing added twice", open("/etc/anvis/agent.env").read() == cur, open("/etc/anvis/agent.env").read())
open("/etc/anvis/agent.env", "w").write(full)
env = open("/etc/anvis/anvisd.env").read()
check("  anvisd's configuration names the server's address", f"ANVIS_SITE_IP={IP}\n" in env, env)
st = os.stat("/etc/anvis/anvisd.env")
check("  readable by root and the panel only", oct(st.st_mode & 0o777) == "0o640", oct(st.st_mode))
check("  the units verify", sh("systemd-analyze", "verify", "/etc/systemd/system/anvisd.service",
                               "/etc/systemd/system/anvis-agent.service").returncode == 0,
      sh("systemd-analyze", "verify", "/etc/systemd/system/anvisd.service", "/etc/systemd/system/anvis-agent.service").stderr)
check("  nothing started", sh("systemctl", "is-active", "anvisd").returncode != 0 and panel("/") == "old panel")
check("  the containers' firewall in place and enabled with docker, not started",
      os.access("/usr/sbin/anvis-firewall", os.X_OK) and os.path.exists("/etc/systemd/system/anvis-firewall.service")
      and sh("systemctl", "is-enabled", "anvis-firewall").returncode == 0
      and sh("systemctl", "is-active", "anvis-firewall").returncode != 0,
      sh("systemctl", "is-enabled", "anvis-firewall").stdout)
# a test node: no Let's Encrypt, quotas or enforcement here
open("/etc/anvis/anvisd.env", "a").write("ANVIS_ACME_DIRECTORY=off\nANVIS_QUOTA_MOUNT=off\nANVIS_GUARD=off\n")

r = cut("preflight")
check("preflight", r.returncode == 0, r.stdout + r.stderr)

# ---- rehearse ---------------------------------------------------------------------------
open("/hook.sh", "w").write('#!/bin/sh\ntest -s "$ANVIS_DB" && curl -fs "$ANVIS_URL/healthz" >/dev/null && '
                         'test -n "$ANVIS_USER" && test -n "$ANVIS_PASSWORD" && echo hook-ran > /tmp/hook.out\n')
os.chmod("/hook.sh", 0o755)
r = cut("rehearse", ANVIS_REHEARSE_HOOK="/hook.sh")
check("rehearse", r.returncode == 0 and "rehearsal: all good" in r.stdout, r.stdout + r.stderr)
check("  its hook ran against the scratch panel and database",
      os.path.exists("/tmp/hook.out") and open("/tmp/hook.out").read() == "hook-ran\n")
check("  the import answers through /ispmgr", "func=user lists" in r.stdout, r.stdout)
check("  nothing left behind", not [d for d in os.listdir("/var/tmp") if d.startswith("anvis-rehearsal")]
      and not os.path.exists("/var/lib/anvis/anvis.db") and "16099" not in sh("ss", "-ltn").stdout)
check("  the old panel kept answering", panel("/") == "old panel")

# ---- a switch that cannot finish rolls itself back ------------------------------------------
open("/root/platform.env", "w").write(f"ISPMANAGER_URL=https://{HOST}:1500\nISPMANAGER_USERNAME=billing\n"
                                      f"ISPMANAGER_PASSWORD='{STAFF_PW}'\n")
good_env = open("/etc/anvis/anvisd.env").read()
open("/etc/anvis/anvisd.env", "a").write("ANVIS_SITE_IP=not-an-address\n")
r = cut("switch", "-staff-env", "/root/platform.env")
check("a switch whose panel does not start fails", r.returncode != 0, r.stdout + r.stderr)
check("  and rolls back: the old panel answers", panel("/") == "old panel" and "rolling back" in r.stdout, r.stdout + r.stderr)
check("  not switched", "not switched" in cut("status").stdout)
check("  root's crontab as it was", digest("/var/spool/cron/root") == before["/var/spool/cron/root"])
open("/etc/anvis/anvisd.env", "w").write(good_env)

# ---- switch ---------------------------------------------------------------------------------
APP = "import time; time.sleep(7001)"
subprocess.Popen([f"{MGR}/bin/core", "-c", "import subprocess, sys, time; subprocess.Popen(['/usr/bin/python3', '-c', "
                  f"{APP!r}]); time.sleep(7000)"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
alive = lambda pat: sh("pgrep", "-f", pat).returncode == 0
check("the old core runs, with an account's app it started", until(lambda: alive(f"^{MGR}/bin/core ") and alive("time.sleep.7001")))
r = cut("switch", "-staff-env", "/root/platform.env")
check("switch", r.returncode == 0, r.stdout + r.stderr)
check("  the password is not printed", STAFF_PW not in r.stdout + r.stderr)
h = panel("/healthz")
check("  AnvisPanel answers on the old panel's address", '"version":"0.0.1"' in h.replace(" ", ""), h)
doc = panel("/ispmgr", {"func": "user", "out": "json", "authinfo": f"billing:{STAFF_PW}"})
try:
    names = sorted(e["name"] if isinstance(e["name"], str) else e["name"]["$"] for e in json.loads(doc)["doc"]["elem"])
except (ValueError, KeyError) as e:
    names = [repr(e), doc[:300]]
check("  the platform's account signs in and sees the imported accounts", "uxsaaa1" in names and "uxsaaa" in names, names)
doc = panel("/ispmgr", {"func": "scheduler", "su": "uxsaaa1", "out": "json", "authinfo": f"billing:{STAFF_PW}"})
try:
    jobs = json.loads(doc)["doc"].get("elem", [])
    jobs = [{k: (v.get("$", "") if isinstance(v, dict) else v) for k, v in j.items()} for j in (jobs if isinstance(jobs, list) else [jobs])]
except (ValueError, KeyError) as e:
    jobs = [repr(e), doc[:300]]
check("  the job the account had switched off came along, still off",
      any(isinstance(j, dict) and j.get("command") == "/usr/bin/php -f queue.php" and j.get("active") == "off" for j in jobs), jobs)
cron = sh("crontab", "-l").stdout
check("  the old panel's cron jobs are off", all(l.startswith("#") for l in cron.splitlines() if MGR in l), cron)
check("  other cron lines untouched", "\n15 4 * * *\t/usr/local/bin/someone-elses-job\n" in cron and "MAILTO" in cron, cron)
check("  the old panel's server is stopped and disabled", sh("systemctl", "is-active", "ihttpd").returncode != 0 and
      sh("systemctl", "is-enabled", "ihttpd").returncode != 0)
check("  mgrctl was told to exit", "-m ispmgr exit" in open("/var/log/mgrctl.calls").read())
check("  its core cannot be started again", os.stat(f"{MGR}/bin/core").st_mode & 0o111 == 0)
check("  its core has stopped", until(lambda: not alive(f"^{MGR}/bin/core ")))
check("  the app it had started still runs", alive("time.sleep.7001"))
check("  challenges come from AnvisPanel's webroot", "/var/lib/anvis/acme-challenge/" in open("/etc/nginx/vhosts-includes/letsencrypt.conf").read())
check("  the certificate copy is root's only", oct(os.stat("/etc/anvis/tls/panel.key").st_mode & 0o777) == "0o600")
r = cut("switch")
check("a second switch is refused", r.returncode != 0 and "already switched" in r.stderr, r.stderr)

# ---- finish: the sites' traffic log moves out of the old panel's directory -------------------
agent_env = digest("/etc/anvis/agent.env")
os.makedirs(f"{MGR}/var", exist_ok=True)
open(f"{MGR}/var/nginx.log.work", "w").write("a.example.uz 10 90\n")  # set aside by the agent's last call
open(f"{MGR}/var/nginx.log", "w").write("b.example.uz 1 1\n")        # written since
r = cut("finish")
check("finish", r.returncode == 0, r.stdout + r.stderr)
env = open("/etc/anvis/agent.env").read()
check("  the agent counts AnvisPanel's own log", " --traffic-log /var/log/nginx/anvis-traffic.log" in env
      and f"{MGR}/var/nginx.log" not in env and env.count("--traffic-log") == 1, env)
check("  every site writes it", open("/etc/nginx/vhosts-includes/anvis-traffic.conf").read()
      == "access_log /var/log/nginx/anvis-traffic.log anvis_traffic;\n" and not os.path.exists(TRAFSTAT))
check("  nginx -t passes", sh("nginx", "-t").returncode == 0, sh("nginx", "-t").stderr)
work = open("/var/log/nginx/anvis-traffic.log.work").read() if os.path.exists("/var/log/nginx/anvis-traffic.log.work") else ""
check("  what the old log still held is counted next", work == "a.example.uz 10 90\nb.example.uz 1 1\n", work)
check("  nothing of it is left under the old panel's directory",
      not os.path.exists(f"{MGR}/var/nginx.log") and not os.path.exists(f"{MGR}/var/nginx.log.work"))
check("  the agent runs again", sh("systemctl", "is-active", "anvis-agent").returncode == 0)
check("  the disabled page, Apache's ACME alias and proftpd's log moved",
      all(MGR not in open(p).read() for p in MOVED)
      and "alias /usr/share/anvis/disabled/;" in open("/etc/nginx/vhosts-includes/disabled.conf").read()
      and "Alias /.well-known/acme-challenge/ /var/lib/anvis/acme-challenge/\n" in open("/etc/httpd/conf.d/letsencrypt.conf").read()
      and open("/etc/proftpd/conf.d/trafflog.conf").read() == "TransferLog\t/var/log/proftpd/xferlog\n", r.stdout)
check("  the page itself is the one visitors saw", open("/usr/share/anvis/disabled/index.html").read() == "old disabled page\n")
check("  httpd -t passes", sh("httpd", "-t").returncode == 0, sh("httpd", "-t").stderr)
drop = open("/deploy/systemd/anvis-restart.conf").read()
check("  the node's servers start again after a failure (drop-ins)",
      all(open(f"/etc/systemd/system/{u}.service.d/anvis-restart.conf").read() == drop for u in ("nginx", "httpd", "crond"))
      and not os.path.exists("/etc/systemd/system/exim.service.d/anvis-restart.conf"), r.stdout)
check("  what still reads the old panel's directory is listed, file and paths only",
      f"left  /etc/nginx/vhosts-includes/guard.conf still reads {MGR}/tmp/guard.sock\n" in r.stdout
      and "1 file(s) above still need" in r.stdout and GUARD_SECRET not in r.stdout + r.stderr
      and "/etc/nginx/vhosts/" not in r.stdout and "nginx-trafstat" not in r.stdout, r.stdout)
r = cut("finish")
check("  a second finish changes nothing", r.returncode == 0 and "finished already" in r.stdout
      and open("/etc/anvis/agent.env").read() == env, r.stdout + r.stderr)
os.rename("/etc/nginx/vhosts-includes/disabled.conf", "/root/disabled.conf")
os.rename("/etc/nginx/vhosts-includes/guard.conf", "/root/guard.conf")
r = cut("finish")
check("  and says when nothing reads it any more", "nothing outside the sites reads" in r.stdout, r.stdout)
os.rename("/root/disabled.conf", "/etc/nginx/vhosts-includes/disabled.conf")
os.rename("/root/guard.conf", "/etc/nginx/vhosts-includes/guard.conf")
check("  status says so", "finished since" in cut("status").stdout)

# ---- rollback -------------------------------------------------------------------------------
r = cut("rollback")
check("rollback", r.returncode == 0, r.stdout + r.stderr)
check("  the old panel answers again", panel("/") == "old panel", panel("/"))
check("  its server enabled again", sh("systemctl", "is-enabled", "ihttpd").returncode == 0)
check("  its core can be started again", oct(os.stat(f"{MGR}/bin/core").st_mode & 0o777) == "0o755")
check("  root's crontab byte for byte", digest("/var/spool/cron/root") == before["/var/spool/cron/root"], sh("crontab", "-l").stdout)
check("  the nginx include byte for byte", digest("/etc/nginx/vhosts-includes/letsencrypt.conf") == before["/etc/nginx/vhosts-includes/letsencrypt.conf"])
check("  the old traffic include byte for byte, AnvisPanel's gone", digest(TRAFSTAT) == before[TRAFSTAT]
      and not os.path.exists("/etc/nginx/vhosts-includes/anvis-traffic.conf")
      and not os.path.exists("/etc/nginx/conf.d/anvis-traffic-format.conf"))
check("  agent.env as before finish", digest("/etc/anvis/agent.env") == agent_env, open("/etc/anvis/agent.env").read())
check("  the restart drop-ins are gone", not [d for d in os.listdir("/etc/systemd/system")
                                          if os.path.exists(f"/etc/systemd/system/{d}/anvis-restart.conf")])
check("  the moved files byte for byte", all(digest(p) == before[p] for p in MOVED),
      [p for p in MOVED if digest(p) != before[p]])
check("  not finished any more", "finished" not in cut("status").stdout)
check("  the panel's nginx site is gone, nginx -t passes", not os.path.exists("/etc/nginx/conf.d/anvis-panel.conf")
      and sh("nginx", "-t").returncode == 0)
check("  AnvisPanel stopped", sh("systemctl", "is-active", "anvisd").returncode != 0 and sh("systemctl", "is-active", "anvis-agent").returncode != 0)
check("a second rollback is refused", cut("rollback").returncode != 0)

# ---- runtime: the accounts' image, checked before it is "latest" -------------------------------
os.makedirs("/root/rt/bin", exist_ok=True)
open("/root/rt/Dockerfile", "w").write("FROM scratch\n")
open("/root/rt/bin/docker", "w").write('#!/bin/sh\necho "$*" >> /root/rt/docker.calls\n')
open("/root/rt/runtime-it.sh", "w").write('#!/bin/sh\necho "PASS image $RUNTIME_IMAGE"\n[ ! -e /root/rt/fail ] || { echo "FAIL php"; exit 1; }\n')
for f in ("/root/rt/bin/docker", "/root/rt/runtime-it.sh"):
    os.chmod(f, 0o755)
rt_env = {"ANVIS_CUTOVER_RUNTIME_DIR": "/root/rt", "PATH": "/root/rt/bin:" + os.environ["PATH"]}
open("/root/rt/fail", "w").close()
r = cut("runtime", **rt_env)
calls = open("/root/rt/docker.calls").read()
check("runtime: an image failing its checks is not made latest",
      r.returncode != 0 and "FAIL php" in r.stderr and "build" in calls and "tag " not in calls, r.stdout + r.stderr + calls)
os.remove("/root/rt/fail")
r = cut("runtime", **rt_env)
calls = open("/root/rt/docker.calls").read().splitlines()
built = [c.split()[3] for c in calls if c.startswith("build")][-1]
check("runtime: built, checked, then latest", r.returncode == 0 and calls[-1] == f"tag {built} anvis-runtime:latest"
      and built.startswith("anvis-runtime:") and "1 checks passed" in r.stdout, r.stdout + r.stderr + str(calls))

# ---- retire: the point of no return ---------------------------------------------------------
r = cut("retire")
check("retire before a switch is refused", r.returncode != 0 and "not switched" in r.stderr, r.stderr)
r = cut("switch", "-public-url", "http://panel.example")
check("a public URL that is not https:// is refused", r.returncode != 0 and "https://" in r.stderr
      and not os.path.exists("/var/lib/anvis-cutover/switched"), r.stderr)
r = cut("switch", "-staff-env", "/root/platform.env", "-public-url", "https://panel.example/")
check("switch again, with the panel's new address", r.returncode == 0, r.stdout + r.stderr)


def public(name, scheme="https"):
    port = 443 if scheme == "https" else 80
    return sh("curl", "-sk", "-o", "/dev/null", "-w", "%{http_code} %{redirect_url}", "--max-time", "10",
              "--resolve", f"{name}:{port}:127.0.0.5", f"{scheme}://{name}/healthz").stdout


check("  the panel answers on its own name", public("panel.example").startswith("200"), public("panel.example"))
r = sh("curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", "--max-time", "10", "-k",
       "--resolve", f"panel.example:1455:{IP}", "https://panel.example:1455/healthz")
check("  and on its own port", r.stdout == "200", r.stdout + r.stderr)
check("  and sends http there", public("panel.example", "http") == "301 https://panel.example/healthz",
      public("panel.example", "http"))


def spoofed(n):
    r = sh("curl", "-sk", "--max-time", "10", "--resolve", f"panel.example:1455:{IP}", "-H", f"X-Real-IP: 203.0.113.{n}",
           "--data", "func=auth&out=json&username=spoofer&password=wrong", "https://panel.example:1455/ispmgr")
    try:
        return json.loads(r.stdout)["doc"]["error"]["$object"]
    except (ValueError, KeyError):
        return r.stdout[:200]


tries = [spoofed(n) for n in range(1, 8)]
check("  a client's own X-Real-IP is not believed (sign-in limits go by its real address)", tries[-1] == "throttle", tries)
hdr = sh("curl", "-skI", "--max-time", "10", "--resolve", "panel.example:443:127.0.0.5", "https://panel.example/mancgi/dbadmin")
check("  the public site sends no Referer on (dbadmin's address carries the session)",
      "referrer-policy: no-referrer" in hdr.stdout.lower(), hdr.stdout)
check("  a name without a site never gets the panel", public("shop.example") == "000 "
      and public("shop.example", "http") == "000 ", public("shop.example") + "|" + public("shop.example", "http"))


def answer(path, *more):
    a = ["curl", "-sk", "-o", "/dev/null", "-w", "%{http_code} %{redirect_url}", "--max-time", "10",
         "--resolve", f"{HOST}:1500:{IP}", *more, f"https://{HOST}:1500{path}"]
    return sh(*a).stdout


check("  a browser on the old address goes to the new one, path kept",
      answer("/ispmgr?func=auth&key=k1") == "301 https://panel.example/ispmgr?func=auth&key=k1", answer("/ispmgr?func=auth&key=k1"))
check("  the health check is answered there", answer("/healthz").startswith("200"), answer("/healthz"))
check("  a program asking with out= is answered there", answer("/ispmgr?func=whoami&out=json")[:3] not in ("301", "000"),
      answer("/ispmgr?func=whoami&out=json"))
check("  and one using a session (auth=)", answer("/mancgi/dbadmin?auth=s1&elid=x")[:3] not in ("301", "000"),
      answer("/mancgi/dbadmin?auth=s1&elid=x"))
check("  and one posting", answer("/ispmgr", "--data", "func=whoami&out=json")[:3] not in ("301", "000"),
      answer("/ispmgr", "--data", "func=whoami&out=json"))
log_ = open("/var/log/nginx/anvis-old-port.log").read()
check("  its log keeps paths, never their query (sessions, one-time keys)",
      "/ispmgr" in log_ and "key=k1" not in log_ and "auth=s1" not in log_, log_[-600:])
r = cut("retire")
check("retire before finish is refused", r.returncode != 0 and "finish first" in r.stderr, r.stderr)
check("finish again", cut("finish").returncode == 0)
r = cut("retire")
check("retire while a file still reads the directory is refused, nothing changed",
      r.returncode != 0 and "guard.conf" in r.stdout and os.path.isdir(MGR)
      and sh("rpm", "-q", "ispmanager-pkg-test").returncode == 0, r.stdout + r.stderr)
os.remove("/etc/nginx/vhosts-includes/guard.conf")
# a template of the previous panel that nginx does not load does not hold retire up
os.makedirs("/etc/nginx/modules-includes/nginx_proxy", exist_ok=True)
open("/etc/nginx/modules-includes/nginx_proxy/nginx_proxy.conf", "w").write(f"location /x/ {{\n\talias {MGR}/www/letsencrypt/;\n}}\n")
BL = "/etc/nginx/vhosts-includes/blacklist-nginx.conf"
open(BL, "w").write(f"\tlocation @blacklist {{\n\tproxy_redirect off ;\n\tproxy_pass http://unix:{MGR}/tmp/ddos.sock;\n"
                    f"\t\tproxy_set_header X_ISP_FIREWALLSEC {GUARD_SECRET};\n\t}}\n")
os.makedirs("/etc/cagefs", exist_ok=True)
open("/etc/cagefs/cagefs.mp", "w").write(f"/var/lib/mysql\n%{MGR}/www\n!/usr/share/zoneinfo\n")
r = cut("retire")
check("retire", r.returncode == 0, r.stdout + r.stderr)
mp = open("/etc/cagefs/cagefs.mp").read()
check("  CageFS no longer mounts its directory, the other mounts kept",
      f"#anvis-cutover# %{MGR}/www" in mp and "\n/var/lib/mysql\n" in "\n" + mp and "!/usr/share/zoneinfo" in mp
      and f"%{MGR}/www" in open("/var/lib/anvis-cutover/files/etc/cagefs/cagefs.mp").read(), mp)
check("  a file nginx does not load is named, not counted", "unused /etc/nginx/modules-includes/nginx_proxy/nginx_proxy.conf" in r.stdout, r.stdout)
check("  the request-limit page is nginx's own, the token never printed",
      "return 429;" in open(BL).read() and MGR not in open(BL).read() and GUARD_SECRET not in r.stdout + r.stderr
      and GUARD_SECRET in open("/var/lib/anvis-cutover/files" + BL).read()
      and oct(os.stat("/var/lib/anvis-cutover/files" + BL).st_mode & 0o777) == "0o600")
check("  nginx -t passes", sh("nginx", "-t").returncode == 0, sh("nginx", "-t").stderr)
check("  its packages are out of the package database, their files kept",
      sh("rpm", "-q", "ispmanager-pkg-test").returncode != 0 and open("/etc/ispmanager-test.conf").read() == "kept\n"
      and os.path.exists("/var/lib/anvis-cutover/rpmdb-before-retire.tgz"))
check("  its directory moved aside, not deleted", not os.path.exists(MGR)
      and any(d.startswith("mgr5.retired-") for d in os.listdir("/usr/local")))
cron = sh("crontab", "-l").stdout
check("  its cron lines gone, the others kept", "#anvis-cutover#" not in cron and MGR not in cron
      and "/usr/local/bin/someone-elses-job" in cron, cron)
check("  its server stays off", sh("systemctl", "is-active", "ihttpd").returncode != 0)
h = panel("/healthz")
check("  AnvisPanel keeps answering", '"version":"0.0.1"' in h.replace(" ", ""), h)
r = cut("rollback")
check("  rollback refused from now on", r.returncode != 0 and "retired" in r.stderr, r.stderr)
check("  status says so", "retired" in cut("status").stdout)
check("  a second retire changes nothing", "retired already" in cut("retire").stdout)
r = cut("install", "/work/rel", "-pubkey", key)
check("  a later release installs without the previous panel's files", r.returncode == 0
      and "No such file" not in r.stderr + r.stdout, r.stdout + r.stderr)

# the old port closes once programs use the panel's own (1455)
r = cut("old-port", "off")
check("old-port off is refused while a program called the old port in the last hour",
      r.returncode != 0 and "last hour" in r.stderr and os.path.exists("/etc/nginx/conf.d/anvis-panel.conf"), r.stdout + r.stderr)
r = cut("old-port", "off", "-force")
check("old-port off -force", r.returncode == 0 and not os.path.exists("/etc/nginx/conf.d/anvis-panel.conf"), r.stdout + r.stderr)


def until(cond, tries=75):
    """cond() polled until true (nginx lets a port go, or takes it, a moment after a reload)"""
    for _ in range(tries):
        if cond():
            return True
        time.sleep(0.2)
    return False


check("  the old port no longer answers", until(lambda: answer("/healthz").startswith("000")), answer("/healthz"))
check("  the panel answers on its own port", public("panel.example").startswith("200") and sh(
    "curl", "-sk", "-o", "/dev/null", "-w", "%{http_code}", "--resolve", f"panel.example:1455:{IP}",
    "https://panel.example:1455/healthz").stdout == "200")
check("  status says so", "old port is closed" in cut("status").stdout)
check("  a second off changes nothing", "closed already" in cut("old-port", "off").stdout)
r = cut("old-port", "on")
check("old-port on opens it again", r.returncode == 0 and os.path.exists("/etc/nginx/conf.d/anvis-panel.conf"), r.stdout + r.stderr)
check("  the old port answers again", until(lambda: answer("/healthz").startswith("200")), answer("/healthz"))

log = open("/var/log/anvisd.service.log").read() if os.path.exists("/var/log/anvisd.service.log") else ""
errors = [l for l in log.splitlines() if '"level":"ERROR"' in l]
check("anvisd logged no errors", not errors, "\n".join(errors[:5]))
sys.exit(1 if fails else 0)
