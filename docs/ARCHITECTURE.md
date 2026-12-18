# AnvisPanel — Architecture

AnvisPanel is a free, self-hosted web-hosting control panel for any Linux server; its first
production deployment is the xosting.net shared-hosting platform. It manages Linux hosting accounts end to end — sites, PHP, SSL, mail, DNS, databases,
FTP, files and cron — and isolates accounts from one another with cgroups v2 (AnvisGuard).

It has three faces:

1. **The panel** at `https://anvis.xosting.net` — the web UI customers, resellers and staff use.
   Its layout follows the conventions of classic hosting panels (navigation tree on the left,
   list views with a toolbar, edit forms beside the list), so anyone who has used a hosting
   panel before is productive immediately. All code, design and assets are AnvisPanel's own.
2. **A native REST API** (`/api/v1`) — what the panel's UI uses.
3. **An ISPmanager 6 compatible endpoint** (`/ispmgr`) — speaks the same wire protocol as the
   panel it replaces, so the platform's existing clients (`hosting-service` in xosting-backend,
   the mobile panel at m.xosting.net) keep working with **no code changes**: only their base
   URL changes. See [ISPMGR-COMPAT.md](ISPMGR-COMPAT.md).

---

## 1. Goals and non-goals

**Goals**

- Replace a licensed panel without downtime for the live hosting accounts.
- Wire-compatible `/ispmgr` endpoint for every function the platform calls today.
- Adopt the existing server as it is: the same paths and configuration layout, imported state.
- Least privilege: the API daemon never runs as root.
- Every mutating action audited; every slow action an observable job.
- Run on CloudLinux 9 today and on AlmaLinux 9 after the CloudLinux licence is dropped.
- Install on any supported server with one command; nothing in the core is specific to one
  hosting company (platform-specific functions live in an extension, `internal/ext/xosting`).
- Scale from one server to a fleet without a rewrite: see [SCALING.md](SCALING.md).

**Non-goals (for now)**

- Multi-server clusters in the first release — but every interface is built for them now
  (node-addressed agent RPC, store interface, idempotent jobs); see [SCALING.md](SCALING.md).
- Re-implementing panel features the platform does not use (Docker, Git deploy, Node.js apps,
  one-click installers). They can be added behind the same interfaces later.

---

## 2. System overview

```
             customers · resellers · staff                hosting-service     mobile panel
                        │  https://anvis.xosting.net       (xosting-backend)   (m.xosting.net)
                        ▼                                         │  ISPmanager 6 wire protocol
            ┌────────────────────────┐                             │  POST /ispmgr func=… out=json
            │ nginx  (TLS, rate limit,│◄────────────────────────────┘
            │ real IP, HTTP/2)        │
            └───────────┬────────────┘
                        │ 127.0.0.1:1600
 ┌──────────────────────┴───────────────────────────────────────────────────────┐
 │ anvisd                                   (system user "anvis", unprivileged) │
 │                                                                               │
 │  ┌─────────────┐   ┌───────────────┐   ┌────────────────────────────────┐    │
 │  │ Web UI      │   │ REST /api/v1  │   │ /ispmgr compatibility facade   │    │
 │  │ (embedded)  │   │               │   │ func dispatcher · doc encoder  │    │
 │  └─────────────┘   └───────┬───────┘   └───────────────┬────────────────┘    │
 │                            └──────────┬────────────────┘                     │
 │                     service layer (accounts, resellers, presets, sites,      │
 │                     certificates, mail, dns, databases, ftp, files, cron)    │
 │                                       │                                      │
 │      store (SQLite, WAL)   ·   job queue   ·   audit log   ·   metrics       │
 └───────────────────────────────────────┬──────────────────────────────────────┘
                                         │ unix socket, typed RPC (no shell strings)
 ┌───────────────────────────────────────┴──────────────────────────────────────┐
 │ anvis-agent                                       (root, minimal surface)    │
 │ users & quotas · vhost files · service reloads · PHP-FPM pools · mail maps · │
 │ MySQL grants · PowerDNS · proftpd · ACME · cgroups v2 (AnvisGuard)           │
 └───────────────────────────────────────┬──────────────────────────────────────┘
                                         ▼
   nginx + Apache (httpd) · PHP · exim + dovecot · PowerDNS · MySQL · proftpd · XFS quotas
```

### 2.1 Processes

| Process | Runs as | Role |
|---|---|---|
| `anvisd` | `anvis` (no shell, no sudo) | HTTP server: UI, REST API, `/ispmgr` facade, sessions, jobs, store |
| `anvis-agent` | `root` | Executes a fixed set of typed privileged operations requested by `anvisd`. Written in **Rust**: the one process that runs as root gets memory safety without a garbage collector, a small static binary and no runtime dependencies (`agent/`) |
| `anvis-php@<account>` | the account's UID | One PHP-FPM master per account, inside the account's cgroup (AnvisGuard) |

The agent listens on `/run/anvis/agent.sock` (mode 0660, group `anvis`). It accepts only
operations from a closed list (`user.create`, `vhost.write`, `quota.set`, …), each with a typed,
validated argument struct. It never builds shell command lines from strings: external tools are
called with `exec.Command(path, args...)` and fixed argument positions.

File-manager operations (`file.*`) run in a short-lived child process that has dropped to the
account's UID/GID before touching the file system, so the kernel enforces ownership — a path
traversal bug cannot reach another account's files.

---

## 3. Design principles

1. **Drop-in compatibility.** `/ispmgr` returns the same document shape as ISPmanager 6:
   `{"doc": {...}}`, scalars as `{"$": "…"}`, empty values as `{}`, lists in `elem`, select
   lists in `slist`, errors as `doc.error` with `$type` / `$object` / `msg`. Golden structure
   fixtures captured (redacted) from the live panel guard this in tests.
2. **Adopt, don't rebuild.** AnvisPanel uses the layout already on the server — homes under
   `/var/www/<account>/data`, vhosts in `/etc/nginx/vhosts/<account>/<site>.conf` and
   `/etc/httpd/conf/vhosts/<account>/`, certificates in `/var/www/httpd-cert/<account>/`,
   logs in `/var/www/httpd-logs/`. The importer reads the previous panel's state once; existing
   sites keep serving throughout.
3. **Desired state → render → validate → swap.** The store holds the desired state. Renderers
   produce configuration files; the agent writes them atomically (temp file + `rename`), runs
   the service's own validator (`nginx -t`, `httpd -t`, `exim -bV`), reloads, and restores the
   previous file if validation fails. Re-running any operation is safe (idempotent).
4. **Least privilege, defence in depth.** Unprivileged API, closed privileged operation set,
   per-operation input validation, UID-dropped file access, systemd sandboxing of PHP.
5. **Everything observable.** Structured JSON logs, Prometheus metrics, an append-only audit log
   of every mutation (who, what, when, from which IP, result), and jobs with visible states.

---

## 4. Data model

The store is **SQLite in WAL mode** (pure-Go driver, CGO-free static binary).

Why not MySQL or PostgreSQL? The panel must keep working when MySQL is down — repairing MySQL
is one of its jobs — and it must not depend on the Docker stack of the platform. SQLite gives a
single-file database that is trivially backed up (`VACUUM INTO`) and survives every service
outage the panel is there to fix.

Core tables (simplified):

| Table | Key columns |
|---|---|
| `accounts` | name (`uxs…`), uid, level (user 16 · reseller 24 · admin 30), owner (reseller), preset, status (active/suspended), created_at |
| `presets` | name, level, limits (JSON: disk, inodes, sites, domains, mailboxes, dbs, ftp, cpu, mem, io, nproc, ep) |
| `sites` | name, account, aliases, docroot, php_version, php_mode, https, cert, redirect_http, gzip, cache, status |
| `certificates` | name, account, names, issuer (letsencrypt/selfsigned/custom), not_after, state (processing/issued/failed), last_error |
| `mail_domains`, `mailboxes`, `mail_aliases` | domain, account, quota, password hash (dovecot scheme), forwards, autoresponder |
| `dns_zones`, `dns_records` | mirror of PowerDNS for zones the panel owns |
| `databases`, `db_users` | name (`<account>_<db>`), account, server, grants |
| `ftp_users` | name, account, home, password hash |
| `cron_jobs` | account, schedule, command, enabled |
| `sessions`, `login_keys` | panel sessions; one-time login keys (`session.newkey`) |
| `jobs` | kind, target, state, attempts, last_error, timestamps |
| `audit_log` | at, actor, ip, func, target, params (secrets stripped), result |

Passwords are never stored in plaintext. Panel logins use Argon2id; mail and FTP hashes use the
schemes their daemons verify (dovecot `{SHA512-CRYPT}`, proftpd crypt).

---

## 5. Authentication and authorisation

- **Panel sign-in**: username + password, optional TOTP (RFC 6238), sessions as HttpOnly
  `Secure` `SameSite=Lax` cookies, CSRF token on every mutation.
- **`/ispmgr` callers**: `authinfo=user:password` per request (what the existing clients send),
  `su=<account>` to act as an account (admin/reseller only, and resellers only for their own
  clients), and `func=auth&username=…&key=…` one-time keys created by `session.newkey`.
- **Roles** follow the levels the platform already uses: user (16), reseller (24), admin (30).
  Every service-layer call receives the acting principal; ownership checks live in the service
  layer, not in the HTTP handlers, so the UI, the REST API and `/ispmgr` share one rule set.
- **Brute-force protection**: per-IP and per-account rate limits on every credential check;
  failures logged for fail2ban.

---

## 6. Engine — what each subsystem drives

| Subsystem | Drives | Notes |
|---|---|---|
| Accounts | `useradd`/`usermod`/`userdel`, homes, XFS user quotas (blocks + inodes) | suspend = lock login + disable sites + stop PHP pool + mail suspend |
| Web | nginx front + Apache back vhosts, same layout as today | gzip, browser cache, HTTP→HTTPS redirect, aliases, error pages |
| PHP | today: alt-php via LSAPI (CloudLinux) · after migration: PHP-FPM per account | version list from what is installed (`slist php_version`) |
| SSL | ACME (Let's Encrypt), HTTP-01 via webroot; self-signed stand-in until issued | respects LE rate limits: reuses a valid cert covering the same names |
| Mail | exim domain/user maps, dovecot passwd-file, DKIM keys | quotas, aliases, forwards, autoresponder; Roundcube keeps working |
| DNS | PowerDNS (database backend) | zone templates; DNSSEC deliberately opt-in |
| Databases | MySQL users, databases, grants, per-user resource limits | phpMyAdmin single sign-on via one-time token |
| FTP | proftpd virtual users | chrooted to the account's home |
| Files | UID-dropped child process | list, upload, download, edit, copy, move, chmod, zip/extract |
| Cron | per-account crontab, commands wrapped to run inside the account's cgroup | |
| Limits | AnvisGuard: cgroups v2 slices, PHP-FPM sandboxing | replaces CloudLinux LVE/CageFS — see [ANVISGUARD.md](ANVISGUARD.md) |

---

## 7. Jobs

Slow or remote work runs in a job queue persisted in SQLite: certificate issuance, backups,
account deletion, bulk preset changes. A job moves through `queued → running → done | failed`
with bounded retries and exponential back-off. `/ispmgr` maps job state onto the fields its
clients poll (`letsencrypt_processing`, `letsencrypt_verifying`, …), so a client that polled the
old panel needs no change.

---

## 8. Frontend

React + TypeScript, built with Vite and embedded into the `anvisd` binary (`embed.FS`), so a
release is a single file. The UI follows the established hosting-panel layout — navigation tree,
list pages with toolbar actions (create, edit, delete, suspend, resume), filterable and sortable
tables, edit forms, a dashboard with usage meters — with AnvisPanel's own design system, light
and dark themes, Uzbek / Russian / English, and open-source icons (Lucide, ISC licence).

---

## 9. Deployment

- `anvisd` and `anvis-agent` ship as static Go binaries with systemd units
  (`deploy/systemd/`), hardened with `ProtectSystem=strict`, `NoNewPrivileges`, capability
  bounding where possible.
- nginx serves `anvis.xosting.net` (TLS) and proxies to `127.0.0.1:1600`. The panel binds to
  loopback only.
- Backups: nightly `VACUUM INTO` snapshot of the store, kept with the platform's backups.

---

## 10. Migration (cut-over)

See [ROADMAP.md](ROADMAP.md) for dates and [CUTOVER.md](CUTOVER.md) for the tool and runbook. In short:

1. **Build alongside.** ISPmanager stays authoritative; AnvisPanel runs in read-only shadow mode.
2. **Import + diff.** The importer copies state from the previous panel's database; every read
   function on `/ispmgr` is compared field by field against the old panel's answer.
3. **Cut over.** Freeze provisioning, final import, stop the old panel's own daemon (system
   services — nginx, Apache, exim, MySQL — keep running and sites stay up), point
   `hosting-service` and the mobile panel at AnvisPanel, run the platform's end-to-end suites.
4. **Rollback window.** Cut-over happens while the old licence is still valid; rollback is
   pointing the two base URLs back.
5. **Afterwards**: PHP-FPM migration per account, AnvisGuard enforcement, then the
   CloudLinux → AlmaLinux conversion in a maintenance window with a full server snapshot.

---

## Languages: the right tool per component

| Component | Language | Why |
|---|---|---|
| `anvisd` (control plane) | Go | high-concurrency HTTP, fast builds, one static binary, rich standard library |
| `anvis-agent` (root) | Rust | the privileged surface: memory safety, no GC pauses, `deny_unknown_fields` typed arguments, ~750 KB static binary |
| Verification tools | Python | shadow diff against the live panel, integration tests driving real systems |
| Panel UI | TypeScript (React) | typed UI code, embedded into `anvisd` at build time |

### Agent protocol

One JSON request per line over `/run/anvis/agent.sock` (0660, group of the control plane;
the kernel's `SO_PEERCRED` uid must be on the allow-list). Every request names its `node`, so
the same messages travel over mTLS between machines in a fleet.

| Operation | Effect (idempotent) |
|---|---|
| `ping` | node name and version |
| `account.ensure` | system user + own group, home `<base>/<name>/data`, directory tree with the panel's modes, optional password |
| `account.set_password` / `account.verify_password` | sha512-crypt; verifies legacy md5-crypt and reports `legacy` for re-hashing |
| `account.lock` / `account.unlock` | `!` before the hash (the password survives a suspension); optionally stops the account's processes |
| `account.delete` | clears the uid's quota, stops processes, removes user, tree (no symlink following) and mail spool; deleting a missing account succeeds |
| `quota.set` / `quota.get` | `setquota` / `repquota -O csv` — XFS and ext4 alike |

Accounts below uid 1000, system names and users whose home is outside the account tree are
never created, changed or removed.
