"""Shadow run: the hosting service's own code against AnvisPanel.

Runs inside the hosting-service image (the build that runs live), as deploy/shadow/shadow-it.sh
calls it. Not just its panel client: its provisioning, certificate and lifecycle functions
themselves, with the database session and the event stream replaced by in-memory stand-ins.
Every panel call is the real one.

  platform.py order      a hosting order on a free address: provision_account, the
                         certificate (sync_certificate, as its timer runs it), the HTTPS
                         redirect; writes the account for the mobile panel to
                         /run/shadow/accounts.json
  platform.py reseller   a reseller order: provisioning, a client of its own, what it handed
                         out, a bigger reseller plan, suspend/resume/terminate taking the
                         clients along, the one-time panel sign-in link
  platform.py terminate  the hosting order ends (lifecycle.transition)
"""
import asyncio, http.client, json, logging, os, ssl, socket, sys, uuid
logging.disable(logging.CRITICAL)
from app import certificates, lifecycle, provisioning
from app.config import Settings
from app.ispmanager import ISPManagerClient, ISPManagerError
from app.models import AccountStatus, HostingAccount

PANEL = "http://anvis:1600"
STATE = "/run/shadow"
fails = 0


def check(name, cond, detail=""):
    global fails
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f"  [{detail}]"), flush=True)
    fails += 0 if cond else 1


class Redis:
    """the event stream: what was published, in order"""
    def __init__(self):
        self.events = []

    async def xadd(self, stream, fields, **_):
        self.events.append(fields.get("type") or fields.get(b"type"))
        return "0-%d" % len(self.events)


class Session:
    """the database: accounts by id, nothing else (no test-user rows)"""
    def __init__(self, rows):
        self.rows = rows

    async def get(self, model, key):
        return self.rows.get(key) if model is HostingAccount else None

    async def commit(self):
        pass

    async def __aenter__(self):
        return self

    async def __aexit__(self, *_):
        return False


class State:
    def __init__(self):
        self.settings = Settings(ispmanager_url=PANEL, ispmanager_username="billing",
                                 ispmanager_password=os.environ["STAFF_PW"],
                                 database_url="postgresql+asyncpg://shadow@localhost/shadow",
                                 jwt_secret=os.environ["JWT_SECRET"],
                                 hosting_server_ip=socket.gethostbyname("anvis"),
                                 free_subdomain_zone="e2e-host.uz")
        self.ispmanager = ISPManagerClient(PANEL, "billing", os.environ["STAFF_PW"])
        self.redis = Redis()
        self.rows = {}

    def sessionmaker(self):
        return Session(self.rows)


def account(state, plan, domain, username, free=None):
    a = HostingAccount(id=uuid.uuid4(), user_id=uuid.UUID(os.environ["SHADOW_USER"]), plan_code=plan,
                       domain=domain, free_subdomain=free, panel_username=username,
                       server=state.settings.hosting_server_name, status=AccountStatus.PENDING)
    state.rows[a.id] = a
    return a


def fetch(host, https=False):
    """status and Location of GET / on the node for a site name, and the certificate's issuer"""
    ctx = ssl.create_default_context(); ctx.check_hostname = False; ctx.verify_mode = ssl.CERT_NONE
    conn = (http.client.HTTPSConnection("anvis", 443, timeout=5, context=ctx) if https
            else http.client.HTTPConnection("anvis", 80, timeout=5))
    try:
        conn.request("GET", "/", headers={"Host": host})
        r = conn.getresponse()
        return r.status, r.getheader("Location") or ""
    except OSError as e:
        return 0, str(e)
    finally:
        conn.close()


def served_by(host):
    ctx = ssl.create_default_context(); ctx.check_hostname = False; ctx.verify_mode = ssl.CERT_NONE
    with socket.create_connection(("anvis", 443), timeout=5) as raw:
        with ctx.wrap_socket(raw, server_hostname=host) as tls:
            return tls.getpeercert(binary_form=True) or b""


def users(rows):
    return {u["name"]: u for u in rows}


async def order(state):
    c = state.ispmanager
    # the plan the mobile suite's order uses, with the live preset's limits
    await c.call("preset.edit", sok="ok", name="start", level="16", limit_quota="10240", limit_webdomains="4",
                 limit_emails="5", limit_emaildomains="4", limit_db="3", limit_ftp_users="3",
                 limit_scheduler="5", limit_domains="5", limit_shell="on")
    free = "xs9001.e2e-host.uz"
    a = account(state, "hosting-start", free, provisioning.generate_username(free), free=free)
    await provisioning.provision_account(state, a.id, provisioning.generate_password())
    check("provision_account: the order is active", a.status == AccountStatus.ACTIVE, a.last_error)
    check("  the panel user exists on its plan's preset",
          users(await c.list_users()).get(a.panel_username, {}).get("preset") == "start")
    check("  the site belongs to it", await c.web_domain_owner(free) == a.panel_username)
    php = _v((await c.call("webdomain.edit", su=a.panel_username, elid=free)).get("php_lsapi_version"))
    check(f"  the site runs the platform's default PHP ({php})", php == state.settings.default_php_version)
    check("  provisioned event published", "hosting.account.provisioned" in state.redis.events, state.redis.events)
    # provision_account ordered the certificate right away (the free address points here)
    check("  certificate ordered from the CA", a.ssl_state == "pending" and a.ssl_cert == free + "_le1",
          (a.ssl_state, a.ssl_cert))
    for _ in range(90):  # the timer's next runs
        await certificates.sync_certificate(state, a.id)
        if a.ssl_state != "pending":
            break
        await asyncio.sleep(1)
    check(f"sync_certificate: issued ({a.ssl_state})", a.ssl_state == "issued")
    st, loc = fetch(free)
    check(f"  HTTP now redirects to HTTPS ({st})", st == 301 and loc.startswith("https://" + free))
    check("  HTTPS serves the CA's certificate", b"Pebble" in served_by(free))
    await certificates.sync_certificate(state, a.id)
    check("  a later run leaves it alone", a.ssl_state == "issued" and a.ssl_cert == free + "_le1")
    os.makedirs(STATE, exist_ok=True)
    row = {"id": str(a.id), "user_id": str(a.user_id), "plan_code": a.plan_code, "is_reseller": False,
           "domain": a.domain, "free_subdomain": a.free_subdomain, "panel_username": a.panel_username,
           "server": a.server, "status": "active", "created_at": "2026-12-17T00:00:00Z"}
    json.dump({str(a.user_id): [row]}, open(f"{STATE}/accounts.json", "w"))
    json.dump(row, open(f"{STATE}/order.json", "w"))


async def terminate(state):
    row = json.load(open(f"{STATE}/order.json"))
    c = state.ispmanager
    a = account(state, row["plan_code"], row["domain"], row["panel_username"], free=row["free_subdomain"])
    a.status = AccountStatus.ACTIVE
    await lifecycle.transition(state, Session(state.rows), a, AccountStatus.SUSPENDED)
    check("transition: suspended", users(await c.list_users())[a.panel_username].get("active") == "off")
    check("  its site is off", fetch(a.domain, https=True)[0] == 403)
    await lifecycle.transition(state, Session(state.rows), a, AccountStatus.ACTIVE)
    check("transition: active again", users(await c.list_users())[a.panel_username].get("active") == "on")
    await lifecycle.transition(state, Session(state.rows), a, AccountStatus.TERMINATED)
    check("transition: terminated, the user is gone", a.panel_username not in users(await c.list_users()))
    check("  the free address is released", a.free_subdomain is None)
    check("  its site is gone", await c.web_domain_owner(row["domain"]) is None)
    check("  events: suspended, active, terminated",
          [e for e in state.redis.events if e.startswith("hosting.account.")]
          == ["hosting.account.suspended", "hosting.account.active", "hosting.account.terminated"], state.redis.events)


async def reseller(state):
    c = state.ispmanager
    # the shadow node has the first reseller plan; the next one is made here as staff
    # would in the panel
    await c.call("preset.edit", sok="ok", name="rbiznes", level="24", limit_users="10",
                 limit_quota="102400", limit_webdomains="50", limit_emails="100", limit_db="50")
    pw = provisioning.generate_password()
    name = provisioning.generate_reseller_username()  # no site: the name is its "domain"
    a = account(state, "reseller-start", name, name)
    await provisioning._provision_reseller(state, Session(state.rows), a, pw, "rstart")
    check("reseller provisioned", a.status == AccountStatus.ACTIVE, a.last_error)
    me = users(await c.list_users())
    check("  no user row of its own among the hosting accounts, or a reseller one",
          a.panel_username not in me or me[a.panel_username].get("level") in ("24", None))
    limits = await c.preset_limits("rstart")
    check("preset_limits(rstart)", limits.get("limit_users") == "5", limits)
    # the reseller opens a client in its own panel
    r = ISPManagerClient(PANEL, a.panel_username, pw)
    client = "uxs9rc1"
    await r.call("user.edit", sok="ok", name=client, passwd=pw, confirm=pw, limit_quota="1024",
                 limit_webdomains="2", limit_emails="5", limit_db="1")
    big = {"limit_quota": "60000", "limit_webdomains": "2", "limit_emails": "5", "limit_db": "1"}
    mine = await c.reseller_clients(a.panel_username)
    check("reseller_clients: its client", [u.get("name") for u in mine] == [client], mine)
    use = await c.reseller_usage(a.panel_username)
    check("reseller_usage: what it handed out", (use["clients"], use["disk_mb"], use["sites"], use["databases"])
          == (1, 1024, 2, 1), use)
    try:
        await r.call("user.edit", sok="ok", name="uxs9rc2", passwd=pw, confirm=pw, **big)
        check("a client above the plan's disk is refused", False)
    except ISPManagerError as e:
        check("a client above the plan's disk is refused", "limit_quota" in str(e), e)
    await c.change_reseller_preset(a.panel_username, "rbiznes")
    r2 = ISPManagerClient(PANEL, a.panel_username, pw)
    await r2.call("user.edit", sok="ok", name="uxs9rc2", passwd=pw, confirm=pw, **big)
    check("change_reseller_preset: the bigger plan's disk fits", (await c.reseller_usage(a.panel_username))["clients"] == 2)
    await r2.call("user.delete", elid="uxs9rc2")
    a.status = AccountStatus.ACTIVE
    await lifecycle.transition(state, Session(state.rows), a, AccountStatus.SUSPENDED)
    check("suspending the reseller suspends its client", users(await c.list_users())[client].get("active") == "off")
    await lifecycle.transition(state, Session(state.rows), a, AccountStatus.ACTIVE)
    check("resuming it resumes the client", users(await c.list_users())[client].get("active") == "on")
    # the one-time panel link (my.xosting.net's "open the panel" button)
    key = uuid.uuid4().hex
    await c.new_session_key(a.panel_username, key)
    st, loc = get(f"/ispmgr?func=auth&username={a.panel_username}&key={key}")
    check(f"session.newkey: the link opens the panel ({st})", st in (302, 303) and "key=" in loc, loc[:40])
    # the page then redeems the key as the browser does (a POST, so it never sits in a log)
    first = await redeem(a.panel_username, key)
    check("  the key signs the reseller in", bool(first))
    check("  once", not await redeem(a.panel_username, key))
    await lifecycle.transition(state, Session(state.rows), a, AccountStatus.TERMINATED)
    left = users(await c.list_users())
    check("terminating the reseller deletes its client", client not in left and a.panel_username not in left)


async def redeem(user, key):
    """the session id func=auth answers for a one-time key, or "" """
    plain = ISPManagerClient(PANEL, "", "")
    try:
        r = await plain._http.post("/ispmgr", data={"func": "auth", "username": user, "key": key, "out": "json"})
        doc = r.json().get("doc", {})
        return _v(doc.get("auth")) or ""
    finally:
        await plain.aclose()


def get(path):
    conn = http.client.HTTPConnection("anvis", 1600, timeout=10)
    try:
        conn.request("GET", path)
        r = conn.getresponse(); r.read()
        return r.status, r.getheader("Location") or ""
    finally:
        conn.close()


def _v(x):
    return x.get("$") if isinstance(x, dict) else x


async def main(step):
    state = State()
    try:
        await {"order": order, "reseller": reseller, "terminate": terminate}[step](state)
    except Exception as e:  # a crash is a failure with its reason, not a traceback in CI
        check(f"{step}: ran to the end", False, f"{type(e).__name__}: {e}")
    finally:
        await state.ispmanager.aclose()


asyncio.run(main(sys.argv[1]))
raise SystemExit(1 if fails else 0)
