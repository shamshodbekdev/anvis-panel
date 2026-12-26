# ISPmanager 6 compatibility (`/ispmgr`)

AnvisPanel answers the ISPmanager 6 HTTP API on `/ispmgr` so that the existing clients of the
xosting.net platform switch over by changing one base URL:

| Client | Where | Setting to change |
|---|---|---|
| `hosting-service` | xosting-backend, `app/ispmanager.py` | `ISPMANAGER_URL` |
| mobile panel | mobil-panel, `internal/ispmgr` | `ISPMANAGER_URL` |

This document is the contract: the functions those clients call, the fields they read and the
wire format they parse. Interoperability is the only purpose — AnvisPanel implements the
protocol; it contains no code or assets of the panel it replaces.

## 1. Wire format

**Request** — `POST /ispmgr` (`application/x-www-form-urlencoded`; GET with a query string is
accepted too):

| Parameter | Meaning |
|---|---|
| `func` | function name, e.g. `user.edit` |
| `out=json` | JSON answer (absent: binary download functions) |
| `authinfo=user:password` | credentials for this request |
| `auth=<session id>` | alternative: an existing session |
| `su=<account>` | act as this account (admin, or reseller for its own clients) |
| `elid` | the element a function works on (`user.edit elid=uxs1`) |
| `sok=ok` | submit a form; without it `*.edit` returns the form (current values) |
| any other | function parameters |

**Answer** — HTTP 200 with:

```json
{ "doc": {
    "$func": "user", "$lang": "en", "$binary": "/ispmgr",
    "elem": [ { "name": {"$": "uxs1a2b"}, "owner": {}, "active": {"$": "on"} } ],
    "slist": [ { "$name": "php_version", "val": [ {"$key": "8.2", "$": "PHP 8.2"} ] } ]
} }
```

- Every scalar is wrapped: `{"$": "value"}`; an empty value is `{}`.
- A localised label carries the stable key in `$orig`: `{"$": "Issued", "$orig": "ssl_existing"}`.
- Lists are `elem` (AnvisPanel always sends an array; clients also accept a single object).
- A form answer has the field values as top-level keys of `doc`.
- A successful `sok=ok` answers `{"doc": {"ok": {"$type": "form"}}}` plus the usual metadata.

**Errors** — HTTP 200 with `doc.error`:

```json
{ "doc": { "error": { "$type": "exists", "$object": "user", "msg": {"$": "User uxs1 already exists"} } } }
```

`$type` values the clients act on: `exists` (hosting-service treats as "already done"),
`missed` (unknown element), `access` (forbidden), `value` (invalid parameter; `$object` names
the field), `auth` (bad credentials).

## 2. Functions

Legend: **H** = hosting-service, **M** = mobile panel. `su` = called with `su=<account>`.

### Accounts, resellers, presets

| Function | By | Mode | Notes |
|---|---|---|---|
| `user` | H | list | fields read: `name`, `owner`, `active`, `quota_used`, `quota_total`, `limit_webdomains`, `limit_emails`, `limit_db`, `limit_*` |
| `user.edit` | H | form/submit | create (`name`, `passwd`, `confirm`, `preset`), password (`elid`, `passwd`, `confirm`), preset change (`elid`, `preset`, every `limit_*`) |
| `user.suspend` / `user.resume` / `user.delete` | H | action | `elid` |
| `reseller.edit` | H | form/submit | create, password, preset change — as `user.edit`, level 24 |
| `reseller.suspend` / `reseller.resume` / `reseller.delete` | H | action | cascades to the reseller's clients |
| `preset` | — | list | |
| `preset.edit` | H | form | the preset's `limit_*` values; error `missed` when absent |
| `preset.edit` + `sok=ok` | H | submit | AnvisPanel: without `elid` makes a preset (`name`, `level` 16 or 24, `limit_*`); with `elid` changes the `limit_*` sent (empty = unlimited) and `comment`. Counts must be whole numbers, switches `on`/`off`. Accounts keep their limits until moved to the preset again. Errors `exists/preset`, `value/<field>` |
| `preset.delete` | H | submit | AnvisPanel: `elid`; refused with `value/elid` while an account uses the preset |
| `setup` | H | form/submit | AnvisPanel, administrators signed in as themselves: the first-run checklist (`name`, `ns`, `site_ip`, `step_name`, `step_ns`, `step_plan`, `step_totp`, `done`); submit `ns` (two to six host names; replaces `ANVIS_DNS_NS` for new zones) and `done=on/off` |
| `userstat` | M (su) | form | the account's usage counters |

### Sites and certificates

| Function | By | Mode | Notes |
|---|---|---|---|
| `webdomain` | H, M (su) | list | `name`, `owner`, `docroot`, `php`, `php_mode`, `php_version`, `active`, `ipaddr`, … |
| `webdomain.edit` | H, M (su) | form/submit | create: `name`, `aliases`, `owner`, `email`, `secure`, `ssl_cert`, `srv_gzip`, `gzip_level`, `srv_cache`, `expire_times`, `expire_period`, `php`, `php_mode`, `php_lsapi_version`; update: `redirect_http`, `ssl_cert`, PHP; read: `secure`, `ssl_cert`, `slist php_*` |
| `webdomain.suspend` / `webdomain.resume` / `webdomain.delete` | M (su) | action | `elid` |
| `letsencrypt.generate` | H, M (su) | form/submit | form returns `crtname`; submit: `domain_name`, `domain`, `crtname`, `domain_type=web`, `enable_cert`, `email`, `keylen` |
| `sslcert` | H, M (su) | list | `key`, `type` (`$orig`: `ssl_existing`/`selfsigned`/…), `cert_type`, `info` (names), `valid_after` (end date), `letsencrypt_processing`, `letsencrypt_verifying`, `letsencrypt_failed`, `letsencrypt_has_error` |
| `sslcert.setcrt` / `sslcert.delete` | M (su) | submit/action | upload a certificate; delete |

### Mail, databases, FTP, cron

| Function | By | Mode |
|---|---|---|
| `emaildomain`, `emaildomain.edit`, `emaildomain.delete` | H (usage), M (su) | list · form/submit · action |
| `email`, `email.edit`, `email.delete` | H (usage), M (su) | list · form/submit · action |
| `db`, `db.edit`, `db.delete` | H (usage), M (su) | list (an administrator without `su`: every account's databases with `owner`) · form/submit · action |
| `db.users`, `db.users.edit` | M (su) | list · form/submit |
| `ftp.user`, `ftp.user.edit`, `ftp.user.delete` | H (usage), M (su) | list · form/submit · action |
| `domain` | H (usage, su) | list |
| `scheduler`, `scheduler.edit`, `scheduler.delete`, `scheduler.suspend`, `scheduler.resume` | M (su) | list · form/submit · actions ✅ |
| `anvis.app`, `anvis.app.edit`, `anvis.app.delete`, `anvis.app.suspend`, `anvis.app.resume`, `anvis.app.restart`, `anvis.app.log`, `anvis.redis`, `anvis.container.move`, `anvis.container.leave` | AnvisPanel only | list · form/submit · actions (§ Apps) |

### Sessions

| Function | By | Notes |
|---|---|---|
| `session.newkey` | H | `username`, `key`: registers a one-time login key (administrator, or a reseller for its own client; unknown account: `missed`/`users`; key: 32-256 of `A-Za-z0-9_-`) ✅ |
| `auth` | browser | `username`, `key`: see *One-time sign-in* below ✅ |
| `su` | M | `elid=<account>`: returns a session of that account as `auth` (`{"$id": <id>, "$": <id>}`); administrator or the account's reseller, never a suspended account ✅ |
| `whoami` | tests | the account the call acts as (after `su=`) and its level: `user`, `level` (16 account, 24 reseller, 30 administrator) ✅ |
| `logon` | M | `auth=<session id>`: the mobile panel closes the `su` session with it; AnvisPanel ends that session ✅ |
| `GET /mancgi/dbadmin` | M | `auth=<su session>`, `elid=<db>->MySQL`: an HTML page whose `<input>`s `pma_username`, `pma_password`, `server` sign in to phpMyAdmin (cookie auth). See *phpMyAdmin sign-in* below ✅ |

### xosting.net plugin functions

| Function | By | Notes |
|---|---|---|
| `xosting.apply_limits` | H | `elid`; sets the plan's inode limit; returns `inodes`; `clear=yes` removes it |
| `xosting.release_mysql` | H | `elid`; kills the account's MySQL connections, lifts DB restrictions; returns `mysql_users`, `restricted`, `killed` |
| `webdomain.edit` (xosting zone guard) | H | with the xosting extension on: an account acting below administrator (also via `su=`) that saves a name or alias under the platform's zone (`xosting.net`) gets `value(name)`, unless the edited site already answers to it; administrators are not checked |
| `webdomain.delete` (xosting zone guard) | H | with the xosting extension on: below administrator, deleting a site under the platform's zone (the hosting's free address, which could not be added back) gets `value(elid)` and nothing in the request is deleted; suspending it still works; administrators are not checked |

## 3. Not needed

- `file.*` from the platform — the mobile panel has its own file agent and never calls the panel
  for files. AnvisPanel's own file manager uses the functions in "Files (milestone 6)" below.
- Reseller white-label brands — handled by the host bridge (`deploy/ispmanager/reseller-brands.py`
  in xosting-backend); AnvisPanel replaces it natively (custom panel domain per reseller).

## 4. Verification

1. **Golden shapes** — redacted structure (keys and value kinds only, never values) of the live
   panel's answers, in `docs/compat/` and `internal/compat/ispmgr/testdata/`.
2. **Client tests** — the parsers of both clients (`_value`, `_error_message`, `Doc.Rows`,
   `Doc.err`, `flatten`) are re-implemented in tests and run against AnvisPanel's encoder.
3. **Shadow diff** — before cut-over, every read function is called on both panels with the
   same arguments and the flattened answers are compared field by field.
4. **Shadow run** (`make shadow`, `deploy/shadow/`, in CI and ci-local) — the platform's own programs, not
   re-implementations of them, against a disposable node (Rocky Linux 9, real nginx, Apache,
   MySQL, exim, Dovecot, proftpd, cronie, PowerDNS; certificates from Pebble):
   - the hosting service's image (the build that runs live, pinned by its image id): its
     panel client through create → sign-in → password → plan change → suspend → resume →
     site with HTTPS and a certificate → delete; then its own `provision_account`,
     `sync_certificate` and `lifecycle.transition` with the database and the event stream
     replaced by in-memory stand-ins: a hosting order on a free address (certificate ordered,
     issued, HTTPS redirect), a reseller order (a client of its own, the totals it handed out,
     a bigger reseller plan, suspend/resume/terminate taking the client along, the one-time
     panel link), the order's end;
   - the mobile panel built from its source at the commit that runs live, with its file
     agent, on the node: every check of the platform's mobile suite through its API — files
     as the hosting user, sites and PHP versions, certificates (refused while DNS points
     elsewhere, issued when it points here, own certificates), databases, FTP, cron, mail —
     on the order the hosting service provisioned. Its sign-in service, phpMyAdmin and the
     insights service are outside the run (a token is signed with the panel's own secret).

   The live build of the hosting service exists on the platform's server, not in a public
   registry, so its part runs in ci-local (where a missing image is a failure). GitHub's
   runners make the hosting order with the same panel calls instead
   (`deploy/shadow/order_direct.py`) and run the whole mobile suite on it.

   The run fails on any failed check and on any error in the logs of anvisd, the mobile
   panel or the file agent. Last result: 149 checks, all passed.
5. **End-to-end on the server** — the read-only rehearsal (`anvis-cutover rehearse`,
   [CUTOVER.md](CUTOVER.md)) repeats the field-by-field diff on the node; right after the
   switch the platform's suites (`mobile-e2e.sh`, `reseller-e2e.sh`, provisioning) run against
   AnvisPanel on the real node with temporary test accounts that are removed afterwards.

## 5. Parity status

Measured on the production node against the live panel, after an import, with
`deploy/tools/shadow-diff.py --forms` and with the two real clients (the hosting service's
`ISPManagerClient` and the mobile panel's `ispmgr.Client`) pointed at both panels.

| Function | Rows / forms | Result |
|---|---|---|
| `user`, `preset`, `preset.edit` | every account and preset | identical |
| `webdomain` (admin and `su`) | every site | identical |
| `webdomain.edit` (read) | every site | identical: values, `ssl_cert`/`php_lsapi_version` choices, unknown-site error |
| `sslcert`, `domain` | every certificate and zone | identical |
| `userstat` | every account | identical labels, units and limits |
| Client: `preset_limits`, `web_domain_owner`, `certificate_state`, `site_certificate`, `issued_certificate`, `list_users` | all | identical return values |
| Client (mobile): site detail | every site | identical |

**Shadow run on the production node, 2026-12-17 (milestone 9).** A fresh import, an
unprivileged `anvisd` on the loopback with no agent and ACME off, `shadow-diff.py --forms`
over every account (`user`, `preset`, `webdomain`, `sslcert`, `domain`, `db`, `scheduler`,
`userstat`, `webdomain.edit`, `preset.edit`): no errors, the same rows everywhere. Fixed from it:
the database list's `version` (`mysql-8.0.46`, read by the mobile panel) and
`server_hostandport`; sites on the system's own PHP through PHP-FPM ("native") are listed with
`php`, `php_mode`, `php_version` and `handler` as the live panel lists them. 34 of 35 sites
render to the same nginx and Apache configuration (`vhost-diff.py`); the one left is a disabled
site whose Apache host the previous panel removed — it serves the disabled page either way.

**Cut-over rehearsal on the production node, 2026-12-18 (milestone 10).** `anvis-cutover
rehearse` with `deploy/cutover/rehearse-diff.sh`, from the signed release v0.10.0: the same
result — no errors, the same rows, only the differences in the table below and the database
list's `version`, which needs the agent and the rehearsal runs without one; 34 of 35 sites
render the same.

**Rehearsal from v0.11.0, 2026-12-22.** The same result over 44 accounts and 45 sites: no
errors, the same rows and only the differences below, with three found and closed: the jobs
the previous panel switched off (it moves them out of the crontab into
`/usr/local/mgr5/var/disabledcron/<account>`) were not imported; a disabled site was rendered
with its www redirect, which the previous panel drops; and a preset without a Node.js version
(below). 42 of 45 sites render the same before those fixes; the rest are disabled sites.

Differences that remain, none read by the clients:

| Where | Difference | Why it stays |
|---|---|---|
| `user.traff_used`, `userstat` Traffic | counted from the switch on (agent `web.traffic`); the month before the switch is not carried over, and a rehearsal counts nothing | the previous panel's count lives in its own files |
| `userstat` Cron jobs | the live panel reports a used count on accounts that have no jobs; AnvisPanel counts the jobs | AnvisPanel's number is the true one |
| `scheduler` `key` | the live panel's key is the encoded schedule and command, AnvisPanel's a number | the clients pass back the key they were given; nothing stores it |
| `scheduler` `schedule_type` | the live panel names a simple schedule (`every_min` "every minute", `every_week` "weekly", …) from the interval; AnvisPanel says `type_expert` for every job | a label only: `interval` is the same, and no client reads the type |
| `db` `id`, `item`, `has_feature`, `allow_mysqlcheck`, `mysql_check_*` | not sent | the previous panel's own table checker; no client reads them |
| `webdomain` of an application site (Python under PM2) | `handler`, `python*` not sent | display only; the site itself is rendered and served the same |
| `user.letsencrypt_logs_view` | not sent | a page flag of the previous panel |
| `preset.edit` `limit_nodejs_version` of a preset that stores none | the previous panel names the newest release on nodejs.org (fetched daily); AnvisPanel a fixed recent one | a form default sent back unchanged; no Node.js build is picked by it |
| `db.size`, `quota_used`, mailbox use | measured at another moment, or not at all without the node's agent in this run | live numbers |

### Write functions (milestone 3)

| Function | Behaviour (matches the live panel) |
|---|---|
| `user.edit` + `sok=ok`, no `elid` | creates the account: system user through `anvis-agent`, quota from `limit_quota` (and `limit_inodes`), on a CloudLinux node CageFS (`limit_cl_cagefs`) and the LVE limits (`limit_cl_cpu`, `limit_cl_pmem`, `limit_cl_maxentryprocs`, `limit_cl_nproc`, `limit_cl_io`, `limit_cl_iops`; set again when they change, back to the defaults on `user.delete`), record last — a failed step leaves no record and a retry converges. `exists/user` "User with 'x' already exists", `missed/preset` "Template with  'x' does not exist ", `value/name` |
| `user.edit` + `sok=ok` + `elid` | `passwd` changes the password (`confirm` is not checked, as in the live API); `preset` takes all of the preset's limits, `limit_*` fields override them; shell and quota follow the limits |
| `user.suspend` / `user.resume` | locks/unlocks the password (it survives a suspension) and stops the account's processes; repeated calls succeed; group `elid=a, b` is all or nothing; unknown → `missed/elid` |
| `user.delete` | removes the account with everything it has: its sites (vhosts, certificates), cron jobs, MySQL and PostgreSQL databases and users, FTP users, mail domains and boxes, DNS zones and its container with apps and Redis; then the system user, home tree and quota, the record and its sessions. A missing account answers `ok`; a step that fails stops there and a retry carries on |
| `xosting.apply_limits` (extension) | file-count limit from the plan table, the reseller per-GB rule, or the account's own `limit_inodes`; `clear=yes` removes it |

### Site write functions (milestone 4), recorded from the live panel

Captured with a temporary account on the production panel (removed afterwards, CageFS leftover
included):

| Call | Live answer |
|---|---|
| `webdomain.edit` create (admin + `owner`, or `su`) | `ok`, `docroot`, `id` = the site; creates the nginx and Apache hosts, `www/<site>` with a default `index.html`, and with `ssl_cert=selfsigned` a self-signed certificate named after the site (`<site>.crt` + `.key`, no chain file); `aliases` omitted → `www.<site>` |
| … name taken | `exists/name` "Name with 'x' already exists" |
| … an alias taken by another site | `exists/aliases` "Aliases  with 'x' already exists" (two spaces) |
| … `ssl_cert=selfsigned` while a certificate named after the site exists | `value/ssl_cert` "The 'SSL certificate ' field has invalid value. " — checked **before** the name, so a repeated create of an HTTPS site answers this |
| … invalid name | `value/name` "The 'Name' field has invalid value. Invalid domain name  'x'. Enter a second-level domain or higher. It must contain no more than 63 characters on each level and be no more than 255 characters long" |
| … unknown `owner` | `value/owner` "The 'Owner' field has invalid value. " |
| … the owner's site limit reached | `limit/limit_webdomains` "You have exceeded the limit for user <owner> on the maximum number of websites. (limit: N)" |
| `webdomain.edit` update (`elid` + changed fields) | `ok`, `elid`, `docroot`; fields not sent keep their values; `redirect_http=on` on a site without TLS is ignored; an unknown `ssl_cert` is `value/ssl_cert`; unknown `elid` is `value/elid` |
| `webdomain.suspend` | `ok`; again → `ok`; unknown → `missed/elid` " with  'x' does not exist " |
| `webdomain.resume` | `ok` |
| `webdomain.delete` | `ok`; unknown → `ok`; removes the hosts and the site's logs, keeps the files and the certificate |

AnvisPanel answers every row above the same way (`internal/ispfuncs/webdomain_write_test.go`), in
the same order of checks; the site limit is checked after the name clashes, so a retried create
still learns that its site exists. Differences kept on purpose:

- the default `index.html` is not written: an empty document root answers 403 until the customer
  uploads, instead of a page that advertises the panel;
- the DNS zone the panel creates with the site comes with the DNS milestone (5);
- `user.delete` removes the account's sites (configuration, records, node logs) and its
  certificate directory; an account with mail, databases or zones is still refused untouched;
- `user.suspend` turns every site of the account off and `user.resume` back on, as the live panel
  shows them (all sites of suspended accounts are inactive and serve the disabled page).

### Certificates (milestone 4)

`letsencrypt.generate` records an order and answers at once; a worker in `anvisd` issues it
(`internal/certs`) and the clients poll `sslcert`, as with the previous panel:

| State | `sslcert` row |
|---|---|
| ordered, or retrying | `type` `ssl_selfsigned`, `letsencrypt_processing=on`; `letsencrypt_has_error=on` once a try failed |
| issued | `type` `ssl_existing`, `letsencrypt=on`, `valid_after` = end date; with `enable_cert=on` already on the site |
| given up | `letsencrypt_failed=on` (a failed renewal keeps the issued certificate) |

Before the CA is asked, every name is probed over HTTP through the challenge webroot, so names
not pointed at the server yet cost nothing of Let's Encrypt's failed-validation quota (they wait,
and are given up after three days). Refusals of the CA back off 15 min → 12 h, then fail.
Renewals start 30 days before the end. Certificate names follow the panel: `<site>_le<N>`.
Files as on the live nodes: `.crt` (certificate), `.crtca` (with the chain), `.key`, 0600 root.

`sslcert.setcrt` uploads a certificate (the node checks that the key belongs to it);
`sslcert.delete` refuses a certificate a site serves (the node checks it too).

Verified: the ACME client against Pebble in CI (`make acme-it`), and in the shadow run
(`make shadow`, §4) the hosting service ordering through Pebble, validated over HTTP by the
node's real nginx.

Verified in the shadow run (`make shadow`, §4): the hosting service's own client drives `anvisd`
and the Rust agent on a real Rocky Linux 9 system through create → sign-in → password → plan
change → suspend → resume → delete.

Rules the shadow diff uncovered (all covered by unit tests in `internal/ispfuncs`):

- a preset's form fills the limits the preset never stored with the panel's defaults;
- a limit stored empty is "unlimited" and is shown as `0` (list `quota_total`, `userstat` totals);
- the account list shows a quota only when the account or its preset sets a disk size;
- `ssl_issued_success` describes the certificate in use unless it is a failed Let's Encrypt order;
  `ssl_status_le_issued_error` only when the newest order failed;
- the site form hides an alias equal to the site's own name, shows NULL options as the panel's
  NULL rendering (`gzip_level` 1, `expire_times_s`), offers every certificate covering the site
  (failed orders too) and "New self-signed" unless a certificate already has the site's name;
- an unknown `elid` in a form is `value/elid`, not `missed`.

Known differences, closed by later milestones:

| Field | Why | Milestone |
|---|---|---|
| `user.traff_used` | ✅ this calendar month's (UTC) traffic of the account's sites in whole MiB, request plus response, from nginx's traffic log (agent `web.traffic`, collected every 5 minutes; `ANVIS_TRAFFIC=off` stops it). After the switch the month starts again from the switch: the previous panel's count is not carried over | — |
| `userstat` CPU/memory/process usage | ✅ filled by AnvisGuard's sampler (milestone 8): `limit_cl_cpu` (% of one core), `limit_cl_pmem` and `limit_memory` (MiB), `limit_cl_nproc` and `limit_process`, `limit_cl_io` (KB/s), from a sample of the last five minutes | — |
| `user.quota_used` | the old panel caches quota; AnvisPanel reads it live | — (expected) |
| `webdomain.handler`/`python*` for Python sites | Python apps are handled with the runtime work | 4 |
| `db` size, user count, server version | read from MySQL with the DB milestone | 5 |
| `user.letsencrypt_logs_view` | the ACME client keeps its own logs | 4 |

### Mail, FTP and databases (milestone 5), recorded from the live panel

Recorded with a temporary account on the live node (created, inspected, deleted). Hashes masked.

**Mail maps** (exim `lsearch`, key before the first `:`):

| File | Line | Notes |
|---|---|---|
| `/etc/exim/domains` | `<dom>:<dom>:<catch-all>:<suspended>` | catch-all: `/dev/null` (defaction `ignore`, the default) or empty (`error`); suspended `yes`/`no` |
| `/etc/exim/domainips` | `<dom>:<ip>` | outgoing interface |
| `/etc/exim/passwd` | `<addr>:<uid>:<gid>:<quota MB, 0 = none>:<maildir home>:<suspended>` | home `<account home>/email/<dom>/<local>` |
| `/etc/exim/aliases` | `<addr>:<addr>[,<forward>…]:user` | every mailbox has one; forwards are appended |
| `/etc/exim/aliases` | `<alias>@<dom>:<addr>:fwd` | one line per alias (alias field takes local parts, space separated) |
| `/etc/dovecot/dovecot.passwd` | `<addr>:{CRAM-MD5}<hex>:<uid>:<gid>::<home>:::maildir:~/.maildir userdb_quota_rule=*:bytes=<quota>M` | **removed** while the mailbox, its domain or its account is suspended, written back on resume |

Map files are `exim:exim 0600`, `dovecot.passwd` is `root:dovecot 0640`. DKIM: `/etc/exim/ssl/<dom>.private`
(PKCS#8 PEM) and `<dom>.txt` (zone fragment, selector `dkim`), both `exim 0600`; the exim transport signs
when the files exist. The `emaildomain.edit` form of a domain with DKIM on also carries `dkim_txt`, the TXT
record to publish (`dkim._domainkey`). `email` list rows: `name` (address), `active`, `aliases` (count), `forward`
(`a, b`), `size_total`, `size_used`, `responder`, `dontsave`. Mailbox limit error:
`limit/limit_emails` "You have exceeded the limit for user <u> on the maximum number of mailboxes. (limit: N)".

**FTP** (`/etc/proftpd.passwd`, `nobody:nobody 0640`, proftpd `AuthUserFile`): `<name>:<crypt>:<uid>:<gid>::<absolute home>:/bin/false`.
Names carry no account prefix. The old panel writes MD5-crypt (`$1$`); AnvisPanel writes SHA-512 crypt (`$6$`),
which proftpd checks through the system's crypt(3). Suspending removes the line.

**MySQL**: `CREATE USER '<u>'@'localhost'` (`mysql_native_password`),
`GRANT ALL PRIVILEGES ON` `` `<db with _ escaped as \_>`.* `` `TO … WITH GRANT OPTION`, charset `utf8mb4`.
Suspending the account renames every database user's host to `dsbl_localhost`; resuming renames it back.
Deleting the account drops its databases and users.

**MySQL limits** (an AnvisPanel addition: the old panel left them to CloudLinux's MySQL Governor). The plan's
`limit_mysql_maxuserconn`, `limit_mysql_query`, `limit_mysql_update` and `limit_mysql_maxconn` become MySQL's own
`MAX_USER_CONNECTIONS`, `MAX_QUERIES_PER_HOUR`, `MAX_UPDATES_PER_HOUR` and `MAX_CONNECTIONS_PER_HOUR` on every
user of the account (agent `db.limits`): set with a new user, and again on every `user.edit` that changes the
plan or limits (an emptied limit goes back to 0, none). Empty values, as every live plan has today, set nothing.
`ANVIS_MYSQL_QUERY_LIMIT=<seconds>` (10–86400; default off) starts a watchdog in anvisd: every 15 s it stops
(`KILL QUERY`) statements of hosting accounts' users running longer, never the server's own users nor names that
are no account's; each stop goes into the audit log as `db.watchdog` by `system`. Legacy users without the prefix
are not watched.

Some users were made by the old panel **without the account's prefix**. The node agent treats such a user as
the account's while every privilege it has (at `localhost`/`dsbl_localhost`) is on the account's databases and
it has no global privilege: it is suspended, released and resumed with the account and its password can change;
it is never created, and it is dropped with its last database (a later `db.user.drop` answers `not_found`).
The importer gives it the account in the same way, from MySQL's grant table.

**Python and Node.js sites.** The old panel's `python` and `nodejs` tables (one row per site, run by PM2) are
imported as apps of the site's account (`anvis.app`), named after the site (`shop.uz` → `shop-uz`), in the
site's document root, linked to the site when it listened on a socket (`listen_type` 0), active as the site is.
Python's own server (`work_mode` ≠ 0) runs as `anvis-python <server_path> <server_args>`: the runtime's helper
uses `venv`, `.venv` or `env` beside the program and gives the socket as `SOCKET` too. Node.js runs its custom
start command, else its start command, else `node <server_path>`, else `npm start`, after its before-start command
when that was on; `app_env` (JSON or `KEY=value` lines) becomes the app's environment. Python in CGI mode stays a
CGI site. An older panel without these tables imports no apps.

**PostgreSQL** (an AnvisPanel addition; the old panel had no PostgreSQL databases here): `db.edit` with
`server=PostgreSQL` (the form's `server` list offers it when the node can), then `db`, `db.users`,
`db.users.edit`, `db.delete` with the pair `<db>->PostgreSQL`, as for MySQL. Names `<account>_…`, at most 63.
The panel sends the node a SCRAM-SHA-256 verifier, never the password. The database is UTF-8, closed to
PUBLIC (so are the server's `postgres` and `template1`); each of its users gets CONNECT and every privilege,
the first owns it; `CONNECTION LIMIT` is the plan's `limit_mysql_maxuserconn`. Suspending the account makes
its roles `NOLOGIN` and ends their sessions. No `charset`, no phpMyAdmin; listed at `127.0.0.1:5432`
(accounts' containers: the socket in `/run/postgresql`).

**Importing secrets.** The old panel keeps mailbox and FTP passwords encrypted with its own key, so `anvisd import`
takes the hashes the servers check from `dovecot.passwd` and `proftpd.passwd` (a suspended mailbox has no line
and needs a new password), and grants from `mysql -N -B -r -e "SELECT Db, User FROM mysql.db"` (raw: `-B` alone
doubles the backslashes of `\_`). Only counts are printed.

**phpMyAdmin sign-in.** The old panel handed the database user's own password to the form. AnvisPanel keeps only
hashes, so `/mancgi/dbadmin` makes a MySQL user for that sign-in alone: `<account>_S<expiry, 8 hex><4 random hex>`
(upper case, which no customer name can have), `mysql_native_password` from a fresh random password, `ALL
PRIVILEGES` without `GRANT OPTION` on the one database. It lives four hours; `anvisd` sweeps expired ones every ten
minutes, and the account's suspension or release and dropping the database end them at once. The form's action
is `ANVIS_PHPMYADMIN_URL`; at cut-over the panel's address must route `/mancgi/` to `anvisd` as it does `/ispmgr`.

### Cron (milestone 6), recorded from the live panel

| Function | Answer |
|---|---|
| `scheduler` | rows `key` (the job's id), `command`, `interval` (the five crontab fields or `@daily`…), `active` (`on`/`off`), `description` and `dkey` (the same text), `schedule_type` (`$orig` `type_expert`) |
| `scheduler.edit` form | `command`, `description`, `active`, `schedule_type=type_expert`, `input_min`, `input_hour`, `input_dmonth`, `input_month`, `input_dweek` |
| `scheduler.edit` submit | `ok`, `elid` = the job's id. Only `schedule_type=type_expert` (or none); a special such as `@daily` goes in `input_min`. An edit changes only the fields it sends. Errors: `value` (`command`, `description`, `input_min`, `schedule_type`), `limit` (`limit_scheduler`) |
| `scheduler.delete`, `.suspend`, `.resume` | `ok`; `elid` = one id or a list; a job of another account answers `missed` |

The crontab is cronie's spool file `/var/spool/cron/<account>` (root, 0600) in the old panel's layout:
`MAILTO=""`, a `## description` line above each job, one `<schedule>\t<command>` line per job; a job switched off,
and every job of a suspended account, stays in the file commented out with `#`. The file is written whole from the
panel's list, before the store changes, so a refused write changes nothing.

cronie ignores a whole crontab when one line of it is wrong, so the panel and the agent accept a schedule only when
cronie 1.5 does (`internal/crontab`, `agent/src/cron.rs`; the integration test runs `crontab -T` on every accepted
schedule and checks that `crond` runs the jobs as the account). That is narrower than cronie in places: no step after
a single value (`5/10`, which cronie 1.5 refuses too), no reversed ranges, steps up to the field's maximum.

**Importing cron jobs.** `anvisd import -cron-spool /var/spool/cron` reads the crontabs of user-level accounts
only (root's holds the system's jobs). A line the node would refuse is not imported; its count is printed.

### Files (milestone 6)

For a hosting account, signed in or through `su` (staff have no files: `access`). Paths are as the
customer sees them, inside the home (`/www/site.uz`); `..` answers `value`.

| Function | Parameters | Answer |
|---|---|---|
| `file` | `path` (default `/`) | rows `name`, `type` (`dir`, `file`, `link`, `other`), `size`, `mode` (`0644`), `mtime` (UTC), `target` for a link; `path`, `truncated` (`on` past 10 000 entries) |
| `file.mkdir` | `path` | `ok`; `exists` |
| `file.new` | `path` | `ok` — an empty file (AnvisPanel's own function, for the file manager's "new file"); `exists` when anything is there (never emptied) |
| `file.rename`, `file.copy` | `from`, `to` | `ok`; never replaces: `exists` (`to`). A copy takes whole directories, links as links |
| `file.chmod` | `path`, `mode` (octal, at most `777`) | `ok`; never through a link |
| `file.delete` | `path` (1–1000 times) | `ok`, `deleted`; a link goes, not what it points to |
| `file.zip` | `path` (1–1000), `to` (`.zip`, new) | `ok` |
| `file.extract` | `path` (`.zip`, `.tar`, `.tar.gz`/`.tgz`, `.tar.bz2`, `.tar.xz`), `to` | `ok`; never overwrites a file, never writes outside `to` |
| `file.edit` | `path` | form `path`, `content`; UTF-8 text up to 1 MiB, else `value` |
| `file.save` | `path`, `content` (UTF-8, up to 1 MiB) | `ok`; replaces the file at once, keeping its permissions |
| `file.download` | `path` | the file as an attachment (`application/octet-stream`), or an error document |
| `file.upload` | `multipart/form-data`: `path` (the directory), optional `name`, then the file part (fields first) | `ok`, `path`, `size`; up to 2 GiB; replaces a file of that name |

Every job runs on the node in a helper started with the account's uid, gid and groups (`anvis-agent
file-helper`), so the kernel keeps it out of other accounts' and root's files, also through links the
customer planted. Contents move through the panel's spool (`ANVIS_SPOOL`, default `/var/lib/anvis/spool`,
0700, the panel's user): an upload is spooled only after sign-in and spent by the agent; a download's copy is
unlinked as soon as it is opened; anything left by a failure goes after an hour.

### Two-factor sign-in and the throttle (milestone 7)

| Function | Answer |
|---|---|
| `auth` (`username`, `password`, `totp`) | with two-factor sign-in on and no `totp`: `auth`/`totp` (ask for the code); a wrong or used code: `auth`/`totp` again. `totp` is a six-digit code (each works once) or a recovery code (`XXXX-XXXX`, spent) |
| `totp` | form `enabled` (`on`/`off`), `recovery` (unused recovery codes) of the acting name |
| `totp.setup` | own name only; form `secret` (base32), `uri` (`otpauth://totp/…`), `qr` (the QR code of `uri`: rows of `0`/`1`, `\n`-separated). `exists` while on |
| `totp.enable` (`code`) | own name only; `ok`, `recovery` = ten codes, space-separated, shown this once. `value`/`code` for a wrong code |
| `totp.disable` (`code`) | own name: needs a current or recovery code. Staff, or a reseller, acting for an account (`su`): no code (a lost phone); audited |

A name with two-factor sign-in on cannot use `authinfo=user:password`: a password alone is not enough for it
anywhere. The platform's clients sign in as staff without it, so they are not affected. A one-time key
(`session.newkey`) is not asked for a code: the billing system made it for a customer it has signed in.

A password the panel sets (`user.edit`, `reseller.edit`, `email.edit`, `ftp.user.edit`, `db.edit`, `db.users.edit`)
has at least 8 characters and is not the name it guards (`value/passwd`, `value/password`); signing in is not held
to it, so older passwords keep working.

Failed passwords and codes are counted per address and name (5) and per address (30) in 15 minutes; past that the
pair or the address is refused for 15 minutes, its credentials not even checked (`auth`/`throttle` from `func=auth`,
with the minutes left). The address is the peer's, or `X-Real-IP` from a trusted proxy: on the
proxy's own unix socket (`ANVIS_PROXY_SOCKET`) only from a peer running as `ANVIS_PROXY_USER` (the kernel says who,
`SO_PEERCRED`), and the TCP port then believes no one's, so a local program cannot pose as another address; without
that socket, from `ANVIS_TRUSTED_PROXIES` (loopback by default). The installer sets the socket up for nginx. Failures are logged (`sign-in failed`, `ip`, `user`) for fail2ban.

### Journal (milestone 7)

`journal` (`limit` 1–500, default 50; administrators only, not through `su`): the newest audit log entries,
rows `time` (UTC), `user` (`billing` or `billing as uxs1`), `ip`, `func`, `target`, `result` (`ok` or the error).
Parameters are never shown: the log keeps no secrets, but the list stays short.

### One-time sign-in (milestone 6)

`session.newkey` keeps a hash of the key for ten minutes. The browser that opens
`/ispmgr?func=auth&username=<u>&key=<key>` gets `303 See Other` to `/#key=<key>&username=<u>` (no-store,
no-referrer) and nothing is spent yet: the fragment reaches neither a server nor a `Referer`. The panel's page
removes it from the address and posts `func=auth&username=<u>&key=<key>&out=json`, which spends the key and answers
like a password sign-in (`auth`, `user`, `level`). A key works once, only with the name it was made for, and not for
a suspended account; a new password or the account's deletion drops its unused keys. So a session id never travels
in an address, and a link opened twice (a preview bot, a reload) does not lock the customer out by itself.


### Resellers (milestone 8)

A reseller (level 24) exists only in the panel: no system user, no home, no sites. It signs
in with an Argon2id hash kept with the account (`accounts.password_hash`); hosting accounts
keep an empty hash and are checked against the system by the agent.

| Function | Who | Notes |
|---|---|---|
| `reseller` | administrator | rows: `name`, `active`, `fullname`, `preset`, `clients`, `quota_used` (the clients' disk use), `limit_users`, `limit_quota`, `limit_webdomains`, `limit_emails`, `limit_db`, and `given_quota`, `given_webdomains`, `given_emails`, `given_db` (the clients' limits together) |
| `reseller.edit` | administrator | create: `name`, `passwd`, `preset` (a level-24 preset, else `missed/preset`); update: `elid` with `passwd`, `preset` (all of its limits), `limit_*`, `fullname`; a name used by staff is `exists/user` |
| `reseller.suspend` / `reseller.resume` | administrator | the reseller and all of its clients (with their sites, mail, FTP, databases and cron); a suspended reseller cannot sign in |
| `reseller.delete` | administrator | the reseller and all of its clients; an unknown name is ok |

A reseller's preset caps what its clients are given together, checked when it creates a
client and when a client's preset or limits change: `limit_users` (how many clients),
`limit_quota`, `limit_webdomains`, `limit_emails`, `limit_db` (sums of the clients'
limits; a client without a limit counts as unlimited). Over a total:
`limit/<limit>` "Limit exceeded: the reseller r… may give its clients N in all …". A reseller's per-client limits (`limit_cl_cpu`, `limit_cl_pmem`, `limit_cl_nproc`, `limit_cl_io`, `limit_cl_maxentryprocs`) are not summed: a client asked above the reseller's own value (or unlimited when it is set) gets `value/<limit>` "The value is too large …"; the administrator is not held by them. The `user.*` functions
work on hosting accounts only.

### DNS (milestone 8)

Zones are served by the node's PowerDNS (generic MySQL backend). PowerDNS holds the
records; the store holds which account owns which zone. The agent keeps every name inside
its zone, refuses a record id of another zone, checks each value by type, keeps a CNAME
alone, and owns the SOA (its serial goes up with every change).

| Function | Notes |
|---|---|
| `domain` | the account's zones (as before) |
| `domain.edit` | form: `name`, `ip`, `ns`; submit: `name` (IDN accepted), `ip` (IPv4, default `ANVIS_SITE_IP`), `owner` for staff and resellers. The zone gets NS for each of `ANVIS_DNS_NS` (the first is the SOA's primary), A for the name, `www.` and `mail.`, MX 10 `mail.<zone>`, SPF TXT. `limit_domains` counts zones. Without `ANVIS_DNS_NS`: `error/dns` |
| `domain.delete` | `elid` (several, comma-separated); the zone and its records |
| `domain.record` | `elid=<zone>`: rows `rkey` (the record's id), `name` (full name), `rtype`, `value`, `ttl`, `prio`; the SOA is not listed |
| `domain.record.edit` | `plid=<zone>`, `elid=<rkey>` to change one (none: a new record); `name` (`@`, a short name or the full one), `rtype` (A, AAAA, CNAME, MX, TXT, NS, SRV, CAA), `value` (a short host name is one in the zone; TXT is quoted and split into 255-byte strings), `ttl` (60–604800, default 3600), `prio` (MX, SRV). A name with other records cannot take a CNAME: `exists/name` |
| `domain.record.delete` | `plid=<zone>`, `elid=<rkey>[, …]` |

Deleting an account removes its zones. Another account's zone answers `missed/elid`.

### AnvisGuard, observe mode (milestone 8)

The panel samples every hosting account once a minute (`guard.usage` of the agent: the
account's processes in `/proc` — count, resident memory, CPU time, storage bytes),
turns the counters into rates and compares them with the plan's `limit_cl_*`. Samples
are kept for a week. Nothing is limited yet (docs/ANVISGUARD.md, rollout step 1).
`ANVIS_GUARD=off` stops the sampler.

| Function | Who | Notes |
|---|---|---|
| `anvisguard` | administrator (every hosting account), reseller (its clients) | rows: `name`, `owner`, `preset`, `active`, now: `cpu`, `mem_mb`, `procs`, `io_kbs`, `over_now`, `sampled_at`; the last day's peaks: `cpu_max`, `mem_max`, `procs_max`, `io_max`, `minutes` sampled, `over_minutes` (above a limit); the plan: `limit_cl_cpu`, `limit_cl_pmem`, `limit_cl_nproc`, `limit_cl_io`; `enforce`: the slice and pool settings enforcement would set (`CPUQuota=50%; MemoryMax=512M; …`). The list carries `mode=observe` |
| `anvisguard.history` | the account; staff or its reseller with `elid` | `hours` (default 24, at most 168): rows `at` (unix seconds), `cpu`, `mem_mb`, `procs`, `io_kbs`, `over`; the plan's limits as fields |

### Branding (milestone 8)

The server's look and each reseller's (white label). Before sign-in the pages read
`GET /brand.json` — `name`, `color`, `logo` (a URL or "") — chosen by the name the panel
was opened at: a reseller's domain gives its brand, any other name the server's.
`GET /brand/logo?o=<owner>` serves the logo as stored (PNG, JPEG or WebP only: never SVG,
which can carry scripts), with `nosniff` and a sandboxing policy. Putting a reseller's
domain in DNS and getting its certificate is the host's job.

| Function | Who | Notes |
|---|---|---|
| `branding` | anyone signed in | the caller's look: a reseller's own, a reseller's client's that reseller's, else the server's; fields `owner`, `name`, `color`, `domain`, `logo`, `editable` (what the caller may edit: `server`, its own name, or ""). Staff with `elid=<reseller>` read a reseller's |
| `branding.edit` | staff (the server's; a reseller's with `elid`), a reseller (its own) | `name` (up to 40 characters), `color` (`#rrggbb` or ""), `domain` (resellers only; one per reseller: `exists/domain`), `logo` as a multipart file (at most 256 KiB), `logo_delete=on`. Deleting a reseller deletes its brand |

### Apps and containers (AnvisPanel only)

Programs an account runs in its own container (docs/HOSTING-CONTAINERS.md): Python and
Node.js backends of sites, Telegram bots, workers; the account's Redis; the move of an
account into its container. The node is written first (`container.apps`), the store follows.

| Function | Who | Notes |
|---|---|---|
| `anvis.app` | the account (su) | rows `key` (id), `name`, `runtime` (`python`, `node`, `other`), `version`, `runtime_name` ("python 3.12"), `command`, `dir` (inside the home, relative), `socket`, `domain` (the site it serves, or ""), `active` (`on`/`off`), `state` (`running`, `starting`, `stopped`; `unknown` before the account moves), `restarts` |
| `anvis.app.edit` | the account (su) | form: the row's fields and `env`. Submit: `name` (create only; a-z 0-9 - _, up to 40, not `php…` or `redis`: `value/name`, taken: `exists/name`), `runtime`, `version` (python 3.14, 3.12, 3.11, 3.9; node 24, 22, 20, 18; `value/version`), `command` (one line), `dir` (`~/www/bot`, `www/bot` or the full path inside the home), `env` (`KEY=value` lines, up to 50; never journaled), `socket`, `domain` (one of the account's sites, served by this app once the account has moved: nginx proxies to `~/.anvis/run/<name>.sock`; one app per site: `exists/domain`; not the account's: `value/domain`), `active`. At most 50 apps (`limit/apps`). `ok`, `elid` |
| `anvis.app.delete`, `.suspend`, `.resume` | the account (su) | `elid` may list several |
| `anvis.app.restart` | the account (su) | a stopped app: `error/elid`; before the account moves: `error/container` |
| `anvis.app.log` | the account (su) | `log`: the end of the app's log (64 KiB), read as the account in its container |
| `anvis.redis` | the account (su) | form `enabled`, `memory_mb`, `sizes` (32,64,128,256,512), `socket` (the unix socket in the home). Submit `enabled=on` with a size, or off |
| `anvis.container.move` | staff | `elid` = accounts: their processes move into their own containers with the plan's `limit_cl_cpu`, `limit_cl_pmem`, `limit_cl_io`, `limit_cl_nproc` (one core, 1 GB, 100 processes where unset), PHP-FPM for the versions their sites use (`limit_cl_maxentryprocs` children), their apps and Redis, SSH by `limit_shell`. Its sites are written again: PHP from the container's FPM of the site's version (`native`: 8.3), whatever the old mode; a site with an app, to the app. A failed move leaves the account as it was. A moved account's container then follows it: suspended and resumed with it, new limits from `user.edit` at once, removed with it; its cron jobs run in it, CageFS is off, and a site created or given another PHP version first gets that FPM in the container (refused there, the site is not changed). With `ANVIS_NEW_IN_CONTAINER=1` a new account from `user.edit` starts moved; a container the node refuses leaves it on the node (in the audit log) |
| `anvis.container.leave` | staff | `elid` = accounts: the way back from `anvis.container.move`. The account's sites are written for the node's own PHP again (the mode and version they had), then its container is removed and SSH through the gate taken away, its cron jobs run on the node and CageFS is as its plan says; its apps stay in the store. A node that refuses the sites leaves the account moved as it was; an account not moved is left alone |

