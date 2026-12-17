"""Shadow run: the mobile panel's API against AnvisPanel.

Runs on the shadow node (deploy/shadow/shadow-it.sh), where the mobile panel — built from its
own source at the commit that runs live — talks to anvisd instead of the old panel, and its
file agent works on the accounts AnvisPanel made. The checks are those of the platform's
mobile end-to-end suite (xosting-backend deploy/tests/mobile-e2e.sh), with the same names and
expected answers, on the hosting order the platform step provisioned.

Not here: the sign-in through the platform's auth service (a token is signed with the
panel's own secret instead), the phpMyAdmin link (no phpMyAdmin on the node; anvisd's
single sign-on is covered by its own tests) and the insights service (it reads the panel's
audit stream, not AnvisPanel).
"""
import base64, hashlib, hmac, json, os, subprocess, sys, time, urllib.error, urllib.request

M = "http://127.0.0.1:8090"
row = json.load(open("/run/shadow/order.json"))
ACC, PUSER, HOME = row["id"], row["panel_username"], "/var/www/%s/data" % row["panel_username"]
P = f"{M}/v1/accounts/{ACC}"
fails = 0


def b64(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def token(sub):
    now = int(time.time())
    head = b64(json.dumps({"alg": "HS256", "typ": "JWT"}).encode())
    body = b64(json.dumps({"sub": sub, "iss": "xosting-auth", "aud": "xosting-api", "iat": now,
                           "exp": now + 3600, "token_type": "access", "email": "shadow@example.com",
                           "role": "user", "email_verified": True}).encode())
    sig = hmac.new(os.environ["JWT_SECRET"].encode(), f"{head}.{body}".encode(), hashlib.sha256).digest()
    return f"{head}.{body}.{b64(sig)}"


AUTH = {"Authorization": "Bearer " + token(row["user_id"])}
last = {"body": b"", "json": {}}


def req(method, url, data=None, headers=AUTH, raw=None):
    h = dict(headers)
    body = raw
    if data is not None:
        body = json.dumps(data).encode(); h["Content-Type"] = "application/json"
    r = urllib.request.Request(url, data=body, method=method, headers=h)
    try:
        with urllib.request.urlopen(r, timeout=120) as resp:
            code, last["body"] = resp.status, resp.read()
    except urllib.error.HTTPError as e:
        code, last["body"] = e.code, e.read()
    try:
        last["json"] = json.loads(last["body"] or b"{}")
    except ValueError:
        last["json"] = {}
    return code


def check(name, want, got):
    global fails
    ok = want == got
    print(("PASS " if ok else "FAIL ") + f"{name} ({got})" + ("" if ok else f"  [want {want}: {last['body'][:300]!r}]"), flush=True)
    fails += 0 if ok else 1


def j(*path):
    v = last["json"]
    for k in path:
        if isinstance(v, dict):
            v = v.get(k)
        elif isinstance(v, list) and isinstance(k, int) and k < len(v):
            v = v[k]
        else:
            return None
    return v


print("== access")
check("no token is refused", 401, req("GET", P, headers={}))
check("a forged token is refused", 401, req("GET", P, headers={"Authorization": "Bearer eyJhbGciOiJIUzI1NiJ9.e30.x"}))
check("someone else's account is hidden", 404, req("GET", f"{M}/v1/accounts/00000000-0000-0000-0000-000000000001"))
check("overview", 200, req("GET", P))
check("usage", 200, req("GET", P + "/usage"))
items = last["json"] if isinstance(last["json"], list) else last["json"].get("items", [])
check("usage has the disk quota", True, any(i.get("key") == "limit_quota" for i in items))

print("== files (fsagent, as the hosting user)")
check("list home", 200, req("GET", P + "/files?path=/"))
check("mkdir", 201, req("POST", P + "/files/mkdir", {"path": "/e2e"}))
check("save a new file", 200, req("PUT", P + "/files/content", {"path": "/e2e/hello.php", "content": '<?php echo "salom";\n', "create": True}))
check("read it back", 200, req("GET", P + "/files/content?path=/e2e/hello.php"))
check("content matches", '<?php echo "salom";', (j("content") or "").rstrip("\n"))
owner = subprocess.run(["stat", "-c", "%U", HOME + "/e2e/hello.php"], capture_output=True, text=True).stdout.strip()
check("file belongs to the hosting user", PUSER, owner)
blob = os.urandom(300000)
check("upload", 201, req("PUT", P + "/files/upload?path=/e2e/blob.bin", raw=blob, headers={**AUTH, "Content-Type": "application/octet-stream"}))
check("download is byte-identical", 200, req("GET", P + "/files/download?path=/e2e/blob.bin"))
check("uploaded = downloaded", True, last["body"] == blob)
check("upload refuses to overwrite", 409, req("PUT", P + "/files/upload?path=/e2e/blob.bin", raw=blob))
check("copy", 204, req("POST", P + "/files/copy", {"from": "/e2e/hello.php", "to": "/e2e/copy.php"}))
check("copy is on disk", True, os.path.isfile(HOME + "/e2e/copy.php"))
check("rename", 204, req("POST", P + "/files/rename", {"from": "/e2e/hello.php", "to": "/e2e/index.php"}))
check("chmod", 204, req("POST", P + "/files/chmod", {"path": "/e2e/index.php", "mode": "0640"}))
check("mode is 640 on disk", "0o640", oct(os.stat(HOME + "/e2e/index.php").st_mode & 0o777))
check("zip", 201, req("POST", P + "/files/zip", {"paths": ["/e2e/index.php", "/e2e/blob.bin"], "dest": "/e2e/pack.zip"}))
check("extract", 200, req("POST", P + "/files/extract", {"archive": "/e2e/pack.zip", "dest": "/e2e/unpacked"}))
check("zip round trip is byte-identical", True, open(HOME + "/e2e/unpacked/blob.bin", "rb").read() == blob)
check("../ stays inside the home", 404, req("GET", P + "/files/content?path=/../../../etc/passwd"))
os.symlink("/etc/shadow", HOME + "/e2e/evil"); os.lchown(HOME + "/e2e/evil", os.stat(HOME).st_uid, os.stat(HOME).st_gid)
code = req("GET", P + "/files/content?path=/e2e/evil")
check("symlink to /etc/shadow is refused", True, code in (400, 403) and b"root:" not in last["body"])
check("protected folder cannot be deleted", 403, req("POST", P + "/files/delete", {"paths": ["/www"]}))
check("delete", 200, req("POST", P + "/files/delete", {"paths": ["/e2e"]}))
check("gone from disk", False, os.path.exists(HOME + "/e2e"))

print("== sites")
SITE = "shadow-mobile.uz"
check("list", 200, req("GET", P + "/sites"))
check("the hosting's own site runs PHP 7.4", "7.4", ".".join(str(j("items", 0, "php_version") or "").split(".")[:2]))
check("create", 201, req("POST", P + "/sites", {"name": SITE}))
check("details", 200, req("GET", P + "/sites/" + SITE))
check("a new site runs PHP 7.4 by default", "7.4", ".".join(str(j("php_version") or "").split(".")[:2]))
other = next((v["key"] for v in last["json"].get("php_versions") or [] if v["key"] != j("php_version")), None)
check("another PHP version is offered", True, other is not None)
if other:
    check(f"change PHP to {other}", 200, req("PATCH", P + "/sites/" + SITE, {"php_version": other}))
    req("GET", P + "/sites/" + SITE)
    check("PHP version stuck", other, j("php_version"))
check("gzip off", 200, req("PATCH", P + "/sites/" + SITE, {"gzip": False}))
req("GET", P + "/sites/" + SITE)
check("gzip is off", False, j("gzip"))
check("a bad domain is rejected", 400, req("POST", P + "/sites", {"name": "../etc"}))
check("suspend", 204, req("POST", P + f"/sites/{SITE}/suspend"))
check("resume", 204, req("POST", P + f"/sites/{SITE}/resume"))

print("== ssl")
check("overview", 200, req("GET", P + "/ssl"))
check("the site is listed", 1, len([s for s in last["json"].get("sites", []) if s.get("name") == SITE]))
check("no key in the overview", False, b"PRIVATE" in last["body"])
check("the order's certificate from the CA is listed", True,
      any(c.get("kind") == "letsencrypt" and c.get("state") == "valid" for c in last["json"].get("certificates", [])))
check("Let's Encrypt refused while DNS points elsewhere", 409, req("POST", P + "/sites", {"name": "nodns-shadow.uz"}) and
      req("POST", P + "/ssl/letsencrypt", {"site": "nodns-shadow.uz"}))
check("  ... saying so", "dns_not_pointing", j("error", "code"))
# a site whose names point here (the test network's DNS): ordered, validated through the
# node's nginx by the CA, installed, HTTPS redirect on
check("Let's Encrypt for a site that points here", True, req("POST", P + "/ssl/letsencrypt", {"site": SITE}) in (200, 201, 202))
state = ""
for _ in range(90):
    req("GET", P + "/ssl")
    mine = [c for c in last["json"].get("certificates", []) if c.get("kind") == "letsencrypt" and SITE in (c.get("names") or [])]
    state = mine[0].get("state") if mine else ""
    if state not in ("", "pending"):
        break
    time.sleep(1)
check("  issued", "valid", state)


def openssl(*a):
    subprocess.run(["openssl", *a], check=True, capture_output=True)


openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", "/tmp/own.key", "-out", "/tmp/own.crt", "-days", "30",
        "-subj", f"/CN={SITE}", "-addext", f"subjectAltName=DNS:{SITE},DNS:www.{SITE}")
openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", "/tmp/other.key", "-out", "/tmp/other.crt", "-days", "30", "-subj", f"/CN={SITE}")
crt = open("/tmp/own.crt").read()
own = lambda key: {"certificate": crt, "key": open(key).read(), "site": SITE, "name": "e2e_own"}
check("a key that does not match is refused", 400, req("POST", P + "/ssl/certificates", own("/tmp/other.key")))
check("  ... on the key field", "mismatch", j("error", "details", "key"))
check("own certificate uploaded and put on the site", 201, req("POST", P + "/ssl/certificates", own("/tmp/own.key")))
check("the key is not echoed", False, b"PRIVATE" in last["body"])
req("GET", P + "/ssl")
cert_of = lambda: next((s.get("certificate") for s in last["json"].get("sites", []) if s.get("name") == SITE), None)
check("the site uses it", "e2e_own", cert_of())
check("a certificate in use cannot be deleted", 409, req("DELETE", P + "/ssl/certificates/e2e_own"))
check("a certificate kept for later", 201, req("POST", P + "/ssl/certificates", {"certificate": crt, "key": open("/tmp/own.key").read(), "name": "e2e_spare"}))
check("put on the site", 204, req("POST", P + "/ssl/certificates/e2e_spare/assign", {"site": SITE}))
req("GET", P + "/ssl")
check("the site switched to it", "e2e_spare", cert_of())
check("the now unused one deleted", 204, req("DELETE", P + "/ssl/certificates/e2e_own"))
check("a free address of another hosting cannot be added", 409, req("POST", P + "/sites", {"name": "xs99999.e2e-host.uz"}))
check("  ... saying so", "zone_reserved", j("error", "code"))

print("== databases")
DBPW = "Db-" + os.urandom(10).hex() + "A1"
check("create", 201, req("POST", P + "/databases", {"name": "shop", "password": DBPW}))
DB = j("name")
check("name is prefixed with the hosting user", PUSER + "_shop", DB)
check("listed", 200, req("GET", P + "/databases"))
check("database in the list", 1, len([d for d in last["json"].get("items", []) if d.get("name") == DB]))
check("the server's version is shown", True, all((d.get("version") or "").startswith("mysql-8.") for d in last["json"].get("items", [])))
check("change password", 204, req("POST", P + f"/databases/{DB}/password", {"password": "N" + DBPW}))
check("weak password rejected", 400, req("POST", P + "/databases", {"name": "weak", "password": "123"}))
check("delete", 204, req("DELETE", P + f"/databases/{DB}"))

print("== ftp")
check("create", 201, req("POST", P + "/ftp", {"name": "deploy", "home": "/www", "password": DBPW}))
FTPU = j("name")
check("change password", 204, req("POST", P + f"/ftp/{FTPU}/password", {"password": "N" + DBPW}))
check("delete", 204, req("DELETE", P + f"/ftp/{FTPU}"))

print("== cron")
check("create", 201, req("POST", P + "/cron", {"command": "/usr/bin/true", "schedule": "*/15 * * * *", "description": "e2e"}))
JOB = j("id")
check("disable", 200, req("PATCH", P + f"/cron/{JOB}", {"active": False}))
check("is disabled", False, j("active"))
check("enable", 200, req("PATCH", P + f"/cron/{JOB}", {"active": True}))
check("a bad schedule is rejected", 400, req("POST", P + "/cron", {"command": "id", "schedule": "* * * *"}))
check("delete", 204, req("DELETE", P + f"/cron/{JOB}"))

print("== mail")
check("add domain", 201, req("POST", P + "/mail/domains", {"name": SITE}))
check("add mailbox", 201, req("POST", P + "/mail/boxes", {"address": "info@" + SITE, "password": DBPW, "quota_mb": 100}))
check("mailbox listed", 200, req("GET", P + "/mail/boxes"))
check("mailbox in the list", 1, len([b for b in last["json"].get("items", []) if b.get("address") == "info@" + SITE]))
check("change password", 204, req("POST", P + f"/mail/boxes/info@{SITE}/password", {"password": "N" + DBPW}))
check("delete mailbox", 204, req("DELETE", P + f"/mail/boxes/info@{SITE}"))
check("delete domain", 204, req("DELETE", P + f"/mail/domains/{SITE}"))

print("== site removal")
check("delete site", 204, req("DELETE", P + f"/sites/{SITE}"))
check("delete the other site", 204, req("DELETE", P + "/sites/nodns-shadow.uz"))
sys.exit(1 if fails else 0)
