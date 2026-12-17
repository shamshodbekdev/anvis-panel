"""The hosting order of the shadow run, made without the hosting service's image.

The image runs where it is available (ci-local, on the platform's server); a runner that cannot
pull it still runs the mobile suite, on an account made with the panel calls the hosting
service's provisioning makes: preset, user, site on the default PHP, the certificate from the
CA, the redirect to HTTPS. The records of it go where the platform step puts them, for the
accounts API (/run/shadow/order.json, accounts.json). Run on the node with python3 -I.
"""
import json, os, time, urllib.parse, urllib.request, uuid

PANEL = "http://127.0.0.1:1600/ispmgr"
FREE, USER, STATE = "xs9001.e2e-host.uz", "uxs90010a1b", "/run/shadow"


def call(func, **params):
    data = urllib.parse.urlencode({"func": func, "out": "json", "sok": "ok",
                                   "authinfo": "billing:" + os.environ["STAFF_PW"], **params}).encode()
    with urllib.request.urlopen(PANEL, data, timeout=60) as r:
        doc = json.load(r)["doc"]
    if "error" in doc:
        raise SystemExit(f"{func}: {doc['error']}")
    return doc


call("preset.edit", name="start", level="16", limit_quota="10240", limit_webdomains="4", limit_emails="5",
     limit_emaildomains="4", limit_db="3", limit_ftp_users="3", limit_scheduler="5", limit_domains="5",
     limit_shell="on")
pw = uuid.uuid4().hex + "Aa1"
call("user.edit", name=USER, passwd=pw, confirm=pw, preset="start")
call("webdomain.edit", name=FREE, aliases="www." + FREE, owner=USER, email="shadow@example.com", secure="on",
     ssl_cert="selfsigned", srv_gzip="on", gzip_level="5", srv_cache="on", expire_times="expire_times_d",
     expire_period="7", php="on", php_mode="php_mode_lsapi", php_lsapi_version="7.4")
# the certificate, as provisioning orders it, then the timer's runs until it is issued
form = call("letsencrypt.generate", su=USER, sok="", domain_name=FREE)
crt = form.get("crtname", {}).get("$") if isinstance(form.get("crtname"), dict) else form.get("crtname")
crt = crt or FREE + "_le"
call("letsencrypt.generate", su=USER, domain_name=FREE, domain=f"{FREE} www.{FREE}", crtname=crt, domain_type="web",
     enable_cert="on", email="shadow@example.com", keylen="2048")
for _ in range(90):
    certs = {(e.get("key", {}).get("$") if isinstance(e.get("key"), dict) else e.get("key")): e
             for e in call("sslcert", su=USER, sok="").get("elem", [])}
    e = certs.get(crt, {})
    kind = e.get("type", {}).get("$orig") if isinstance(e.get("type"), dict) else e.get("type")
    if kind == "ssl_existing":
        break
    time.sleep(1)
else:
    raise SystemExit(f"the certificate {crt} was not issued")
call("webdomain.edit", su=USER, elid=FREE, redirect_http="on")
row = {"id": "5bd0f2a4-0000-4000-8000-000000009001", "user_id": os.environ["SHADOW_USER"], "plan_code": "hosting-start",
       "is_reseller": False, "domain": FREE, "free_subdomain": FREE, "panel_username": USER, "server": "anvis",
       "status": "active", "created_at": "2026-12-17T00:00:00Z"}
json.dump({row["user_id"]: [row]}, open(f"{STATE}/accounts.json", "w"))
json.dump(row, open(f"{STATE}/order.json", "w"))
print(f"order made directly: {USER} with {FREE}")
