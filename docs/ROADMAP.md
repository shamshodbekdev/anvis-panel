# AnvisPanel — Roadmap

Hard date: the current panel and CloudLinux licences end on **2026-12-28**.
Plan: AnvisPanel takes over by **2026-12-25**, leaving three days in which rolling back to the old
panel is still possible. CloudLinux removal follows as its own, separately rehearsed step.

Each milestone ends with tests green in CI and a commit pushed. A milestone is "done" only when
its functions pass the compatibility tests against the shapes of the live panel.

| Day | Date | Milestone | Deliverables |
|---|---|---|---|
| 1 ✅ | Dec 15–16 | **Foundation** | Architecture, repository, CI. `anvisd` skeleton, config, logging, health. `/ispmgr` wire layer: request parsing (`func`, `authinfo`, `out=json`, `su`, `sok`, `elid`), document encoder, error model, golden-shape tests |
| 2 ✅ | Dec 16–17 | **Store + importer** | SQLite schema + migrations. Importer from the previous panel's MySQL state (accounts, presets, sites, aliases, certificates, mail, databases, FTP). Read functions: `user`, `preset`, `preset.edit`, `webdomain`, `domain`, `emaildomain`, `email`, `db`, `ftp.user`, `sslcert`. Shadow diff tool |
| 3 ✅ | Dec 17–18 | **Accounts** | `anvis-agent` + typed RPC. `user.edit` (create, password, preset with limits), `user.suspend/resume/delete`, XFS quotas incl. inodes (`xosting.apply_limits`), `xosting.release_mysql`, resellers |
| 4 ✅ | Dec 18–19 | **Web + SSL** | Vhost renderer (nginx + Apache, existing layout), `webdomain.edit/suspend/resume/delete`, ACME client, `letsencrypt.generate`, `sslcert`, `sslcert.setcrt`, `sslcert.delete`, job states |
| 5 ✅ | Dec 19–20 | **Mail · DB · FTP** | exim/dovecot maps, `emaildomain.*`, `email.*`; MySQL `db.*`, `db.users*`, phpMyAdmin SSO; proftpd `ftp.user*` |
| 6 ✅ | Dec 20–21 | **Files · cron · sessions** | UID-dropped file agent: `file`, `file.download/upload/save/rename/mkdir/copy/chmod/delete/zip/extract`; `cron*`; `session.newkey`, `auth` key login (`su`, `logon` came with day 5) |
| 7 ✅ | Dec 21–22 | **Panel UI I** | Shell (navigation tree, lists, forms), sign-in + TOTP, dashboard, accounts, sites, SSL |
| 8 ✅ | Dec 22–23 | **Panel UI II + AnvisGuard** | Mail, DNS, databases, FTP, file manager, cron, reseller views, branding, i18n. AnvisGuard in observe mode |
| 9 ✅ | Dec 23–24 | **Shadow run** | Staging copies of `hosting-service` and the mobile panel pointed at AnvisPanel; the platform's e2e suites (mobile 68 checks, reseller, provisioning) run green with temporary test accounts; parity fixes |
| 10 | Dec 24–25 | **Cut-over** | Rehearsal, then cut-over: freeze, final import, stop the old panel daemon, switch base URLs, e2e suites, monitoring. Rollback ready until Dec 28. *Done 2026-12-18:* the tool ([CUTOVER.md](CUTOVER.md): install, rehearse, switch, rollback; tested in CI), the first signed release v0.10.0 installed on the server, the read-only rehearsal there. *Left:* the switch itself, in an agreed window |
| 11 | Dec 18–24 | **UI/UX finish** | *Done 2026-12-18:* a branded sign-in page (the panel's story beside the form, show/hide password, Caps Lock hint, language and theme), the Inter typeface and refreshed design tokens; the file manager in full: new files (`file.new`, never over one that is there) and folders, several items at once (click, Ctrl/⌘, Shift, boxes, Ctrl+A) to copy, move, zip, chmod or delete, a right-click and per-row menu, drag-and-drop uploads of many files with their progress, a full-window editor (line numbers, Ctrl+S, unsaved-change guard), picture preview, permission boxes, list and grid views, keyboard shortcuts. All in the browser test (`make ui-it`) |

## Parallel track: a panel for any server

Run alongside the milestones above (agreed 2026-12-16): AnvisPanel is free (AGPL-3.0) and
installs on any server, not only xosting.net.

| When | Deliverable |
|---|---|
| Day 3 ✅ | Platform-specific functions moved behind an extension (`internal/ext/xosting`); core has no company-specific names; servers without disk quotas supported (`ANVIS_QUOTA_MOUNT=off`) |
| Day 4 ✅ | `deploy/install.sh`: system checks, signed release, stack (nginx, Apache, PHP-FPM, MariaDB/MySQL, fail2ban), units, panel site, first administrator; tested on a fresh Rocky Linux 9 container in CI (`install-it`). Mail/DNS/FTP servers and Ubuntu/Debian next |
| Day 5 ✅ | Load-test tool (`cmd/anvis-loadtest`) + benchmarks; first published numbers ([SCALING.md](SCALING.md) §4: 1 200–1 600 req/s on 2 CPUs, 1 000 clients without errors) |
| Day 8 ✅ | Setup wizard in the UI (admin, TOTP, server name, name servers, first plan) |
| Day 9 ✅ | `anvisctl update/backup/restore`; signed releases built by CI |
| After cut-over | PostgreSQL driver + replicas, multi-node agent over mTLS, Ubuntu/Debian support |

## After cut-over

The full plan for leaving ISPmanager and CloudLinux, duty by duty with its tests, phases and
undo steps: [RETIREMENT.md](RETIREMENT.md).

| When | Step |
|---|---|
| Dec 19–20 ✅ | **Hosting in containers** ([HOSTING-CONTAINERS.md](HOSTING-CONTAINERS.md)): the `anvis-runtime` image (PHP 5.6–8.4 FPM, Python, Node.js, Go, Ruby …); one container per account with the plan's limits (`anvis.container.move`); `anvis-init` keeping PHP-FPM, apps and Redis running; apps and bots from the panel (`anvis.app*`, templates, logs, restart); sites served from the container's PHP-FPM or an app's socket; SSH with the account's password and SFTP into the container (`anvis-ssh` gate); PostgreSQL databases (`db.edit` `server=PostgreSQL`) and Redis per account; the previous panel's Python/Node.js sites imported as apps |
| Dec 21–23 | Firewall for the containers (no host services, no direct SMTP), fail2ban on SSH, a canary account moved on the live node (on the owner's word) |
| Dec 25–27 | Accounts move into their containers one by one (canary first): PHP from LSAPI to FPM, apps, cron, SSH |
| Dec 25–26 | The panel's own certificate (copied from the old panel at the switch) renewed by AnvisPanel's ACME client. *Built 2026-12-22* (CUTOVER.md, "Afterwards"): it starts working with the switch |
| Dec 26–27 | Limits enforced on the containers. *Built 2026-12-22:* MySQL per-user limits from the plan and the long-statement watchdog (`ANVIS_MYSQL_QUERY_LIMIT`, off until the owner picks a value) |
| maintenance window | CloudLinux → AlmaLinux 9 conversion with a full server snapshot; reboot; verification |

## Risks and how they are handled

| Risk | Mitigation |
|---|---|
| A function the clients call behaves differently | Golden-shape tests + shadow diff against the live panel before cut-over; e2e suites of the platform |
| Existing sites break at cut-over | Same on-disk layout; cut-over does not rewrite any vhost; the old panel's daemon is stopped, system services are not |
| Privileged bug | Unprivileged API, closed operation list, typed arguments, no shell strings, UID-dropped file access, audit log |
| CloudLinux conversion fails | Separate step, snapshot first, rehearsed; AnvisPanel works on both OS variants |
| PHP-FPM migration breaks a site | Per-account, canary first, instant switch back while alt-php is still installed |
| Application sites (Python/Node.js under PM2) stop at the next reboot | Their processes run under the account's PM2, started at boot by a `pm2-<account>` unit that goes through CloudLinux's `cagefs_enter` and the previous panel's Node.js build (found by the shadow run). Cut-over keeps that Node.js build installed; the CloudLinux conversion rewrites the unit to start PM2 directly, and the verification step reboots and checks the application answers |
| Time | Scope limited to the functions the platform actually calls (see ISPMGR-COMPAT.md); UI polish continues after cut-over |
