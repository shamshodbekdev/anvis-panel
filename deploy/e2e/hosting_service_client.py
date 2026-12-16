"""End-to-end: the xosting.net hosting service's own ISPmanager client against AnvisPanel.

Runs inside the hosting-service image (deploy/e2e/run.sh); every step is what the billing
system does with a hosting order: create, sign in, password, plan change, suspend, resume,
delete — against anvisd + anvis-agent on a real (container) system.
"""
import asyncio, os, logging, subprocess
logging.disable(logging.CRITICAL)
from app.ispmanager import ISPManagerClient, ISPManagerError
fails = 0
def check(name, cond):
    global fails
    print(("PASS " if cond else "FAIL ") + name); fails += 0 if cond else 1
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
    usage = await c.usage(u)
    check("usage()", "disk_mb" in usage)
    await c.delete_user(u)
    check("delete_user", u not in {x["name"] for x in await c.list_users()})
    await c.delete_user(u)
    check("delete again is ok", True)
    try:
        await c.suspend_user("nosuchuser"); check("suspend missing -> error", False)
    except ISPManagerError as e:
        check("suspend missing -> missed", e.code == "missed")
    await c.aclose()
asyncio.run(main())
raise SystemExit(1 if fails else 0)
