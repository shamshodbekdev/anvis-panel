"""Renders every kind of site with `anvis-agent render` and has the real servers check
the result: `nginx -t` and `httpd -t` in a disposable Rocky Linux 9 container.

Run by `make agent-render-check`; needs nginx and httpd installed (the Makefile does it).
"""
import json
import os
import subprocess
import sys

AGENT = "/usr/sbin/anvis-agent"
EXT = ["jpg", "jpeg", "gif", "png", "svg", "js", "css", "mp3", "ogg", "mpe?g", "avi", "zip",
       "gz", "bz2?", "rar", "swf", "webp", "woff", "woff2"]


def site(name, **kw):
    s = {"account": "u1", "name": name, "aliases": ["www." + name], "docroot": "www/" + name,
         "ips": ["127.0.0.1"], "email": "webmaster@" + name, "active": True,
         "backend": {"kind": "php", "version": "74", "handler": "lsapi"},
         "tls": {"cert": name + "_le1", "chain": True}, "https_redirect": True,
         "gzip_level": 5, "expires": "7d", "static_ext": EXT}
    s.update(kw)
    return s


SITES = [
    site("php.example.uz"),
    site("off.example.uz", active=False),
    site("plain.example.uz", tls=None, https_redirect=False, aliases=[], ips=[]),
    site("hsts.example.uz", hsts=True, www_redirect="from_www"),
    site("towww.example.uz", www_redirect="to_www", https_redirect=False),
    site("app.example.uz", backend={"kind": "app", "socket": 0}, expires="24h"),
    site("static.example.uz", backend={"kind": "static"}, gzip_level=None),
    site("fpm.example.uz", backend={"kind": "php", "version": "84", "handler": "fpm"},
         rate_limit=25, ips=["127.0.0.1", "::1"], tls={"cert": "selfsigned", "chain": False}),
    site("native.example.uz", backend={"kind": "php", "version": "native", "handler": "lsapi"},
         aliases=["www.native.example.uz", "*.native.example.uz"]),
    # an account in its container: PHP-FPM of the version and an app on their sockets in the home
    site("box.example.uz", backend={"kind": "php", "version": "74", "handler": "container"}),
    site("boxapp.example.uz", backend={"kind": "container_app", "app": "api"}),
]

checks = 0


def check(cond, what):
    global checks
    checks += 1
    if not cond:
        print("FAIL:", what)
        sys.exit(1)


def run(*argv, **kw):
    return subprocess.run(argv, capture_output=True, text=True, **kw)


out = run(AGENT, "render", "--dhparam", "/etc/ssl/certs/dh.pem", input=json.dumps(SITES))
check(out.returncode == 0, "render: " + out.stderr)
rendered = json.loads(out.stdout)
check(len(rendered) == len(SITES), "one result per site")

# a rejected site stops everything (nothing half rendered)
bad = run(AGENT, "render", input=json.dumps([site("ok.example.uz"), site("bad;.example.uz")]))
check(bad.returncode != 0 and "bad;" in bad.stderr, "invalid site rejected")

# the account and the files the configuration refers to
run("useradd", "-M", "-d", "/var/www/u1/data", "u1")
os.makedirs("/var/www/httpd-cert/u1", exist_ok=True)
os.makedirs("/var/www/httpd-logs", exist_ok=True)
run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=t",
    "-keyout", "/tmp/k.pem", "-out", "/tmp/c.pem")
run("openssl", "dhparam", "-out", "/etc/ssl/certs/dh.pem", "1024")
for s in SITES:
    if s.get("tls"):
        base = "/var/www/httpd-cert/u1/" + s["tls"]["cert"]
        for ext, src in (("crt", "/tmp/c.pem"), ("crtca", "/tmp/c.pem"), ("key", "/tmp/k.pem")):
            subprocess.run(["cp", src, base + "." + ext], check=True)
    os.makedirs("/var/www/u1/data/" + s["docroot"], exist_ok=True)

for r in rendered:
    for kind in ("nginx", "apache"):
        if r[kind]:
            os.makedirs(os.path.dirname(r[kind]["path"]), exist_ok=True)
            with open(r[kind]["path"], "w") as f:
                f.write(r[kind]["text"])
check(sum(1 for r in rendered if r["apache"]) == 8, "Apache files only for PHP sites")

# node-level files the layout expects
os.makedirs("/etc/nginx/vhosts-includes", exist_ok=True)
with open("/etc/nginx/conf.d/anvis-limits.conf", "w") as f:
    f.write("".join(f"limit_req_zone $binary_remote_addr zone=anvis_r{r}:10m rate={r}r/s;\n"
                    for r in (5, 10, 25, 50, 100, 250)))
conf = open("/etc/nginx/nginx.conf").read()
if "vhosts/*/*.conf" not in conf:
    conf = conf.replace("include /etc/nginx/conf.d/*.conf;",
                        "include /etc/nginx/conf.d/*.conf;\n    include /etc/nginx/vhosts/*/*.conf;")
    open("/etc/nginx/nginx.conf", "w").write(conf)
with open("/etc/httpd/conf.d/zz-anvis.conf", "w") as f:
    f.write("Listen 127.0.0.1:8080\nIncludeOptional conf/vhosts/*/*.conf\n")
open("/etc/httpd/conf/httpd.conf", "a").write("\n")
subprocess.run(["sed", "-i", "s/^Listen 80$/#Listen 80/", "/etc/httpd/conf/httpd.conf"])

n = run("nginx", "-t")
check(n.returncode == 0, "nginx -t:\n" + n.stderr)
a = run("httpd", "-t")
check(a.returncode == 0, "httpd -t:\n" + a.stderr)

# the servers really answer as rendered
run("nginx")
run("httpd")
def curl(host, path="/", scheme="http", ip="127.0.0.1"):
    port = "443" if scheme == "https" else "80"
    r = run("curl", "-sk", "-o", "/dev/null", "-w", "%{http_code} %{redirect_url}",
            "--resolve", f"{host}:{port}:{ip}", f"{scheme}://{host}{path}")
    return r.stdout
os.makedirs("/var/www/u1/data/www/static.example.uz", exist_ok=True)
open("/var/www/u1/data/www/static.example.uz/index.html", "w").write("hi")
open("/var/www/u1/data/www/php.example.uz/a.css", "w").write("x")
check(curl("php.example.uz").startswith("301 https://php.example.uz:443/"), "http → https: " + curl("php.example.uz"))
check(curl("off.example.uz", scheme="https").startswith("403"), "disabled site: " + curl("off.example.uz", scheme="https"))
check(curl("www.hsts.example.uz", scheme="https").startswith("301 https://hsts.example.uz/"), "from www")
check(curl("towww.example.uz").startswith("301 http://www.towww.example.uz/"), "to www")
got = curl("static.example.uz", "/index.html", scheme="https")
check(got.startswith("200"), "static site serves files: " + got + run("tail", "-3", "/var/www/httpd-logs/static.example.uz.error.log").stdout)
check(curl("php.example.uz", "/a.css", scheme="https").startswith("200"), "nginx serves static files of PHP sites")
h = run("curl", "-skI", "--resolve", "php.example.uz:443:127.0.0.1", "https://php.example.uz/a.css").stdout
check("Expires:" in h or "expires:" in h.lower(), "Expires header on static files")
# a site without its own address listens on the default one (0.0.0.0): reach it elsewhere
got = curl("plain.example.uz", ip="127.0.0.2")
check(got.startswith(("502", "503", "403", "200")), "plain site answers: " + got)
check(run("curl", "-sk", "--resolve", "fpm.example.uz:443:[::1]", "-o", "/dev/null", "-w", "%{http_code}",
          "https://fpm.example.uz/").stdout in ("502", "503", "403", "200"), "IPv6 listener")

print(f"render check: {checks}/{checks} OK ({len(SITES)} kinds of sites, nginx -t and httpd -t pass)")
