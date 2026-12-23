# Leaving ISPmanager and CloudLinux — the complete plan

The node runs ISPmanager 6 on CloudLinux 9 today. Both licences end on **2026-12-28**. This plan
covers every step to a node that runs only AnvisPanel and upstream software on AlmaLinux 9.
Each duty either of them performs today is listed with what takes it over, how that is tested,
and what is still open. It was drawn up from a read-only inventory of the live node
(2026-12-23: services, cron jobs, packages, configuration that refers to either product, the
old panel's feature list and database). It is updated as steps are done.

Principles, the same for every phase:

1. **The node first, the old way kept until the new one is checked.** Every step has an undo
   that is written down before the step is taken, and a check that says it worked.
2. **Rehearsed before it is done live.** Every change below has an automated test in CI, in a
   Rocky/AlmaLinux 9 container against the real servers, or is rehearsed on a copy of the node.
3. **Live changes only on the owner's word**, in an agreed window, one phase at a time, with the
   platform's end-to-end suites (mobile panel, reseller, provisioning) run after each.
4. **No customer data is read or moved without need.** Their sites, mail and databases stay
   where they are; only the software around them changes.

## 1. What ISPmanager does on the node, and who does it afterwards

Status: ✅ done and tested in CI · 🟡 built, live step pending · 🔴 open.

| Duty today | Afterwards | Status | Tested by |
|---|---|---|---|
| The panel and its API on port 1500 (`ihttpd`, `core`) | anvisd behind nginx on the same address and port, same certificate | 🟡 switch on the owner's word | cutover-it, rehearsal on live (0 differences, every site's configuration equal) |
| Accounts, plans, limits, suspension, deletion | `user.*`, `preset.*`, agent `account.*`, XFS quotas | ✅ | agent-it, shadow run (149 checks with the platform's own clients) |
| Sites: nginx + Apache vhosts, aliases, redirects, PHP mode and version, disabled page | agent `web.apply/remove`, the same layout and files | ✅ | web-it (real nginx + Apache), render check, vhost-diff on live |
| Site logs and their daily rotation (`/etc/logrotate.d/web/<site>`) | agent writes one rotation file per site, rotated by root in place | ✅ | web-it (real logrotate after nginx reopens) |
| Traffic per site (`nginx-trafstat` log, `ispstat`) | agent `web.traffic`, store per account and month | ✅ | web-it, cutover-it |
| Let's Encrypt for sites (`letsencrypt.check.update`, `acmesh.certs.update`) | anvisd's ACME client and renewal worker | ✅ | acme-it (Pebble) |
| The panel's own certificate | `PanelRenewer` (12 h checks, 30 days ahead) | ✅ | Go tests, acme-it |
| Mail domains, mailboxes, aliases, forwards, catch-all, DKIM keys | agent `mail.*` writing the same exim/dovecot maps | ✅ | mail-it (real exim, Dovecot) |
| **Local mail delivery** (exim → `mgr5/sbin/dovecot_lda`) | exim → Dovecot's LDA directly: `anvis-cutover mail` (undo: `mail undo`) | 🟡 **before 12-28** | mail-it (real exim + Dovecot: before, after, undo) |
| DNS zones (PowerDNS, MySQL backend) | agent `dns.*` | ✅ | dns-it |
| FTP accounts (proftpd `AuthUserFile`) | agent `ftp.*` | ✅ | mail-it |
| MySQL databases and users, phpMyAdmin sign-in | agent `db.*`, `db.session.open` | ✅ | mail-it (MySQL 8) |
| PostgreSQL databases | agent `pg.*` | ✅ | pg-it |
| Cron jobs per account (active and switched off) | agent `cron.*`, importer reads `disabledcron` | ✅ | cron-it, cutover-it |
| File manager | agent `file.*` (UID-dropped) | ✅ | files-it, ui-it |
| Python / Node.js sites | apps in the account's container | 🟡 with the container moves | runtime-it, container-it |
| Node.js version list (`nodejsctl cache_ver`) | anvisd fetches nodejs.org daily | ✅ | Go tests |
| Usage numbers (`usagestat`, `periodic`, `sysinfostat`) | quota and traffic collectors in anvisd | ✅ | Go tests |
| Service monitoring (`srvmon`) | systemd `Restart=on-failure` drop-ins for the node's servers; the platform's own alerting service watches the node | ✅ built, 🟡 with `finish` | install-it, cutover-it |
| System packages (`pkgupdate.sh`, `pkgupgrade.sh`) | the distribution's `dnf` (security updates in a maintenance window) | 🟡 Phase 5 | — |
| Its own log clean-up (`deletearchivelogs`) | goes with the old panel | — | — |
| DNSSEC DS checks (`checkdsrecords`) | not used (DNSSEC is off at the registrar) | — | — |
| Request-limit page of its DDoS service (`ispmanager-ddos`, `tmp/ddos.sock`) | nginx's own `limit_req` page (`anvis-limits.conf`), which the agent already writes | 🟡 Phase 3 | web-it |
| Webmail (Roundcube, its nginx/Apache includes, one-click sign-in plugin) | Roundcube stays (distribution package); its includes are adopted in Phase 3 | 🟡 Phase 3 | — |
| Web statistics (AWStats include) | not used by the platform; dropped or kept as a plain include | 🟡 Phase 3 | — |
| Backups of customer data | none on purpose until S3 storage is bought; the panel's own state: `anvisctl backup` | ✅ (panel) | update-it |
| Fail2ban (sshd, exim, dovecot, proftpd, nginx jails) | stays as it is; the ipset service it uses is adopted in Phase 3 | 🟡 Phase 3 | — |

Features the old panel offers that **nobody uses on this node today** (checked in its
database): autoresponders, mail filters and black/white lists, site redirects and error pages
as separate objects, Git repositories, CMS installation (Ansible), WireGuard, Docker. They are
not needed for leaving it; they are on the "after" list (§7) for the panel's own users.

## 2. What CloudLinux does on the node, and who does it afterwards

| Duty today | Afterwards | Status | Tested by |
|---|---|---|---|
| LVE limits: CPU, memory, IO, processes, entry processes | the account's container: `--cpus`, `--memory`, `--device-*-bps`, `--pids-limit`, FPM `max_children` | ✅ built, 🟡 accounts move in Phase 4 | runtime-it (every limit measured inside a real container) |
| CageFS (each account sees only its own files, its own `/tmp`) | mount and PID namespaces of the container, read-only root, tmpfs `/tmp` | ✅ / 🟡 | container-it |
| alt-php 5.6–8.4 with mod_lsapi, PHP selector, per-account extensions | PHP-FPM 7.4–8.5 (Remi) in the container, the extensions the sites use | ✅ / 🟡 | runtime-it (every version, as the account) |
| Python and Node.js selectors | versions in the runtime image, chosen per app | ✅ / 🟡 | runtime-it |
| MySQL Governor (per-user limits, slow-query kills) | per-user MySQL limits from the plan and the long-statement watchdog | ✅ | mail-it (MySQL 8) |
| MySQL server itself (`cl-MySQL80`, the Governor's build) | upstream MySQL 8.0 from AlmaLinux on the same data directory | 🔴 Phase 5, rehearsed on a copy first | Phase 5 rehearsal |
| Apache and PHP-FPM builds of CloudLinux (`httpd`, `php-fpm`) | AlmaLinux's packages, same configuration | 🔴 Phase 5 | Phase 5 rehearsal |
| SSH into CageFS with `/bin/bash` | `anvis-ssh` gate into the account's container (password and keys) | ✅ / 🟡 | container-it |
| lvestats (usage history) | container metrics read by anvisd | 🟡 Phase 4 | — |
| Kernel with LVE, cgroups v1 | AlmaLinux kernel, cgroups v2 (everything above works on v1 too) | 🔴 Phase 5 | Phase 5 rehearsal |
| A customer service started through `cagefs_enter` (PM2) | the same app under the container's supervisor | 🔴 Phase 4 | container-it |
| Firewall for hosted code (no direct SMTP, no host services) | `anvis-firewall` for the container network | ✅ built, 🟡 installed live on the owner's word | firewall-it |

## 3. What still depends on `/usr/local/mgr5` after the switch

Found on the live node outside the sites' own files (`anvis-cutover finish` lists them again
at any time):

| File | Reads | Moves to |
|---|---|---|
| exim's delivery transport | `sbin/dovecot_lda` | `/usr/libexec/dovecot/dovecot-lda -d $address_data` (CUTOVER.md) |
| nginx and Apache `disabled.conf` | `www/disabled/` | `/usr/share/anvis/disabled/` (as on a fresh install) |
| Apache `letsencrypt.conf` | `www/letsencrypt/` | `/var/lib/anvis/acme-challenge/` (nginx's is moved at the switch) |
| proftpd `trafflog.conf` | `var/xferlog` | `/var/log/proftpd/xferlog` |
| nginx `blacklist-nginx.conf` (`@blacklist`) | `tmp/ddos.sock` | nginx's own limit page; the old service is stopped |
| nginx site traffic include | `var/nginx.log` | `/var/log/nginx/anvis-traffic.log` (`anvis-cutover finish`) |

And the packages that own configuration in use, which **must not simply be removed** (`dnf
remove` would delete the files or save them away as `.rpmsave`):

| Package of the old panel | Owns, still in use |
|---|---|
| its nginx package | `vhosts-includes/letsencrypt.conf` (AnvisPanel's ACME include since the switch), `disabled.conf` |
| its httpd package | `conf.d/letsencrypt.conf`, `disabled.conf`, `z1_home.conf`, `conf.modules.d/11-remoteip.conf` (the visitors' real address behind nginx) |
| its php-fpm package | `php-fpm.d/apache.conf` (a pool) |
| its Roundcube package | webmail's nginx/Apache includes, its FPM pool, the sign-in plugin |
| its ipset package | `ipset.service` (used by the firewall and fail2ban) |
| its php package | `cron.daily/phpsess_cron` (old PHP sessions removed) |

Removing all of them breaks no other package's dependency (`rpm -e --test`, 2026-12-23).

## 4. The phases

Times are proposals; each phase starts on the owner's word.

### Phase 0 — ready (done)

Signed releases from CI; `anvis-cutover` (install, preflight, rehearse, switch, rollback,
finish, status); the current release installed on the node with its units off; the read-only
rehearsal with no differences; preflight all good.

### Phase 1 — the switch (Dec 24–25)

`anvis-cutover switch -staff-env …` (CUTOVER.md). Check: the platform's suites green, a site
made and removed through the platform, a certificate issued, `anvis-cutover status`.
Undo: `anvis-cutover rollback`, any time before the old panel is removed.

### Phase 2 — mail off the old panel's wrapper (before Dec 28)

Whether the old panel's delivery wrapper keeps working once its licence ends is not known, so
it goes before. `anvis-cutover mail` changes the two lines in exim (CUTOVER.md; exim checks the
file before it is used),
`exim -bt` for a mailbox and an alias, one message to a temporary mailbox delivered and read
over IMAP, then removed. Undo: `anvis-cutover mail undo`.

### Phase 3 — detach from `/usr/local/mgr5` (Dec 26–27)

1. `anvis-cutover finish`: the traffic log moves; the list of what still reads the directory.
2. Each file of §3 moved (to be built as part of `finish`, each with its test in cutover-it):
   disabled page, Apache ACME alias, proftpd log, the request-limit page.
3. `anvis-cutover retire` (tested in cutover-it): the request-limit page becomes nginx's own;
   the old panel's services (`ihttpd`, `ispmanager-ddos`) stopped and disabled; its cron lines
   removed; its packages taken out of the package database **without removing their files**
   (`rpm -e --justdb`, the database saved first); `/usr/local/mgr5` moved aside, not deleted.
   It refuses while anything still reads the directory. No rollback after it.
4. Check: `anvis-cutover finish` says nothing reads the directory; nginx -t, httpd -t; every
   site answers as before (status code and size per site, compared with a list taken before);
   mail in and out; FTP sign-in; webmail sign-in; the platform's suites.

Undo: before `retire`, `anvis-cutover rollback`. After it, by hand only: the directory moved
back, the package database from `rpmdb-before-retire.tgz`, the services enabled again.

### Phase 4 — accounts into containers (canary first)

1. `anvis-cutover runtime` (the image, checked); `anvis-firewall apply` and its unit; the sshd
   drop-in (`deploy/ssh/anvis-ssh.conf`); the agent with `--mail-dir /run/anvis-mail` (added
   by `install`).
2. One test account moved and checked (PHP, cron, SSH, mail through the gate, limits), then
   removed with its CageFS directory.
3. A canary customer account chosen with the owner; moved with
   `deploy/cutover/move-accounts.py <account>`; watched for a day.
4. The rest one by one with the same script: every site asked over HTTP and HTTPS before and
   after; an account whose site answers differently goes back at once
   (`anvis.container.leave`: the node's PHP again, as before the move).
5. The PM2 service that starts through `cagefs_enter` becomes an app in its container.

### Phase 5 — CloudLinux → AlmaLinux 9 (maintenance window)

1. **Rehearsal on a copy**: the provider's snapshot restored to a scratch machine without a
   public address; the conversion run there end to end (`cldeploy -c` per CloudLinux's
   documentation, then the AlmaLinux kernel), MySQL replaced by AlmaLinux's MySQL 8.0 on the
   same data directory (`mysql_upgrade` not needed within 8.0; checked with `mysqlcheck`),
   httpd and php-fpm replaced by AlmaLinux's, CloudLinux packages listed and removed, reboot
   into cgroups v2. Every check of Phase 3 repeated, plus: every database opens, the panel's
   suites, containers start with their limits.
2. The same on the live node in the window, after a fresh snapshot.
3. Undo: the snapshot.

### Phase 6 — after

Every site applied once through AnvisPanel (its own rotation files and configuration
everywhere); the old panel's archive and the CloudLinux leftovers removed after a week
without issues; documentation and the platform's runbooks updated.

## 5. Gaps to close before the phases that need them

| Gap | Needed by | Plan |
|---|---|---|
| `finish` moves every §3 file, not only the traffic log | Phase 3 | ✅ traffic log, disabled page (nginx and Apache), Apache's ACME alias, proftpd's log (cutover-it); the mail transport by `anvis-cutover mail` (mail-it); the request-limit page: the site using it re-applied by AnvisPanel (its own limit zones replace the old include), then the old DDoS service stopped |
| Package adoption (`--justdb` after copying) | Phase 3 | ✅ `anvis-cutover retire`, tested in cutover-it with a stand-in package |
| Request-limit page without the old DDoS service | Phase 3 | ✅ `retire` gives `@blacklist` to nginx (429); the site using the old include is re-applied by AnvisPanel |
| Service watch (the old panel restarted crashed servers) | Phase 3 | ✅ `Restart=on-failure` drop-ins (`deploy/systemd/anvis-restart.conf`) for the node's servers: written by the installer and by `anvis-cutover finish`, removed by a rollback (install-it, cutover-it) |
| The accounts' image on the node | Phase 4 | ✅ `anvis-cutover runtime`: built from `deploy/runtime`, made `latest` only after `runtime-it` passes against it |
| PHP's `mail()` and cron mail from inside a container (port 25 is closed there) | Phase 4 | ✅ the agent's mail gate: the image's `sendmail` hands the message to the host's exim as the account (container-it) |
| A way back for one account | Phase 4 | ✅ `anvis.container.leave`: sites on the node's PHP again first, then the container goes |
| Moving accounts safely | Phase 4 | ✅ `deploy/cutover/move-accounts.py`: every site asked before and after; back at once when one answers differently |
| Usage history like lvestats | Phase 4 | container CPU/memory/IO per account in anvisd's store, shown in the panel |
| MySQL and httpd replacement steps | Phase 5 | a script for the rehearsal machine, kept in `deploy/convert/` |

## 6. Risks

| Risk | Handling |
|---|---|
| The delivery wrapper stops at the licence's end | Phase 2 before Dec 28 |
| A package removal deletes configuration in use | `--justdb` after copying; dry run first; rpm database backed up |
| Logs stop rotating after the conversion (upstream logrotate cannot copy a log owned by another user as the account) | AnvisPanel's rotation runs as root in place; every site re-applied in Phase 6 |
| MySQL package change touches the data | rehearsed on the copy; snapshot; the data directory is never removed by the package swap |
| A customer app relied on CageFS paths | found per account in Phase 4, before the conversion |
| The conversion fails half way | done on the copy first; the snapshot |

## 7. After leaving (not needed for it)

Autoresponders and mail filters through Sieve (Dovecot's Pigeonhole is already configured),
Git deployment, one-click CMS installation, customer backups to S3 once bought, Ubuntu/Debian
for other users of the panel, PostgreSQL store and multiple nodes (ROADMAP.md).
