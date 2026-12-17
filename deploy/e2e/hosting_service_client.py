"""End-to-end: the xosting.net hosting service's own ISPmanager client against AnvisPanel.

Runs inside the hosting-service image (deploy/shadow/shadow-it.sh); every step is what the billing
system does with a hosting order: create, sign in, password, plan change, suspend, resume,
the order's site (HTTPS from the start, redirect, certificate), delete — against anvisd +
anvis-agent with real nginx and Apache on a (container) system.
"""
import asyncio, os, logging, subprocess, ssl, http.client
logging.disable(logging.CRITICAL)
from app.ispmanager import ISPManagerClient, ISPManagerError
fails = 0
def check(name, cond):
    global fails
    print(("PASS " if cond else "FAIL ") + name); fails += 0 if cond else 1
def fetch(host, https=False, body=False):
    """status and Location (or the body) of GET / on the node for a site name"""
    if https:
        ctx = ssl.create_default_context(); ctx.check_hostname = False; ctx.verify_mode = ssl.CERT_NONE
        conn = http.client.HTTPSConnection("anvis", 443, timeout=5, context=ctx)
    else:
        conn = http.client.HTTPConnection("anvis", 80, timeout=5)
    try:
        conn.request("GET", "/", headers={"Host": host})
        r = conn.getresponse()
        return r.status, (r.read().decode(errors="replace") if body else r.getheader("Location") or "")
    except OSError as e:
        return 0, str(e)
    finally:
        conn.close()
def served_cert(host):
    ctx = ssl.create_default_context(); ctx.check_hostname = False; ctx.verify_mode = ssl.CERT_NONE
    import socket
    with socket.create_connection(("anvis", 443), timeout=5) as raw:
        with ctx.wrap_socket(raw, server_hostname=host) as tls:
            return tls.getpeercert(binary_form=True) or b""
async def site_steps(c, u):
    d = "e2e-site.uz"
    await c.create_web_domain(d, u, "webmaster@" + d)
    check("create_web_domain", await c.web_domain_owner(d) == u)
    check("site_certificate: self-signed stand-in", await c.site_certificate(u, d) == d)
    st, text = fetch(d, https=True, body=True)
    check(f"HTTPS answers from the new host ({st})", st in (200, 403) and "site disabled" not in text)
    st, _ = fetch("www." + d)
    check(f"HTTP answers before the redirect ({st})", st in (200, 403))
    await c.redirect_to_https(u, d)
    st, loc = fetch(d)
    check(f"redirect_to_https ({st} {loc})", st == 301 and loc.startswith("https://" + d))
    # Let's Encrypt (Pebble here): ordered as certificates.py does, validated over HTTP
    # through the node's nginx, installed and put on the site by the panel
    name = await c.issue_certificate(u, d, [d, "www." + d], "webmaster@" + d)
    check(f"issue_certificate -> {name}", name == d + "_le1")
    state = "processing"
    for _ in range(90):
        state = await c.certificate_state(u, name)
        if state != "processing":
            break
        await asyncio.sleep(1)
    check(f"certificate_state: issued ({state})", state == "issued")
    check("issued certificate is on the site", await c.site_certificate(u, d) == name)
    check("issued_certificate() finds it", await c.issued_certificate(u, [d, "www." + d]) == name)
    check("served over HTTPS, issued by the CA", b"Pebble" in served_cert(d))
    try:
        await c.create_web_domain(d, u, "webmaster@" + d); check("repeated create refused", False)
    except ISPManagerError as e:
        check("repeated create -> value/ssl_cert, as the panel answers", (e.code, e.obj) == ("value", "ssl_cert"))
    try:
        await c.use_certificate(u, d, "nosuchcert"); check("unknown certificate refused", False)
    except ISPManagerError as e:
        check("unknown certificate -> value", e.code == "value")
    await c.suspend_user(u)
    st, text = fetch(d, https=True, body=True)
    check(f"suspended account: its site serves the disabled page ({st})", st == 403 and "site disabled" in text)
    await c.resume_user(u)
    st, loc = fetch(d)
    check(f"resumed account: its site is back ({st})", st == 301)
    return d
async def main():
    c = ISPManagerClient("http://anvis:1600", "billing", os.environ["STAFF_PW"])
    u, pw1, pw2 = "uxs9e2e", "First pass 1", "Second pass 2"
    await c.create_user(u, pw1, "nano")
    users = {x["name"]: x for x in await c.list_users()}
    check("create_user + list_users", u in users and users[u].get("active") == "on")
    check("preset shown", users[u].get("preset") == "nano")
    check("quota_total from preset", users[u].get("quota_total") == "2048")
    me = ISPManagerClient("http://anvis:1600", u, pw1)
    check("account signs in with its password", isinstance(await me.call("webdomain"), dict))
    try:
        await c.create_user(u, pw1, "nano"); check("duplicate refused", False)
    except ISPManagerError as e:
        check("duplicate -> already_exists", e.already_exists if hasattr(e, "already_exists") else e.code == "exists")
    await c.set_password(u, pw2)
    try:
        await me.call("webdomain"); check("old password rejected", False)
    except ISPManagerError:
        check("old password rejected", True)
    me2 = ISPManagerClient("http://anvis:1600", u, pw2)
    check("new password works", isinstance(await me2.call("webdomain"), dict))
    limits = await c.preset_limits("pro")
    check("preset_limits", limits.get("limit_quota") == "20480")
    await c.change_preset(u, "pro")
    users = {x["name"]: x for x in await c.list_users()}
    check("change_preset", users[u].get("preset") == "pro" and users[u].get("quota_total") == "20480")
    await c.suspend_user(u)
    users = {x["name"]: x for x in await c.list_users()}
    check("suspend_user", users[u].get("active") == "off")
    try:
        await me2.call("webdomain"); check("suspended cannot sign in", False)
    except ISPManagerError:
        check("suspended cannot sign in", True)
    await c.resume_user(u)
    check("resume_user + sign in", isinstance(await me2.call("webdomain"), dict))
    d = await site_steps(c, u)
    usage = await c.usage(u)
    check("usage()", "disk_mb" in usage)
    await c.delete_user(u)
    check("delete_user", u not in {x["name"] for x in await c.list_users()})
    check("the account's site went with it", await c.web_domain_owner(d) is None and fetch(d)[0] != 301)
    await c.delete_user(u)
    check("delete again is ok", True)
    try:
        await c.suspend_user("nosuchuser"); check("suspend missing -> error", False)
    except ISPManagerError as e:
        check("suspend missing -> missed", e.code == "missed")
    await c.aclose()
asyncio.run(main())
raise SystemExit(1 if fails else 0)
