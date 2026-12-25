# Cut-over: from ISPmanager 6 to AnvisPanel, and back

`deploy/cutover/anvis-cutover` moves a server that runs ISPmanager 6 to AnvisPanel without
touching what it hosts: nginx, Apache, PHP, mail, MySQL, DNS and FTP keep running throughout,
and sites never stop. It is tested end to end in CI (`make cutover-it`) on a stand-in of such
a server: install, rehearsal, a switch that fails and rolls itself back, a switch, a rollback
that restores every file byte for byte.

```
anvis-cutover preflight                  checks only
anvis-cutover install <release>          programs, user, units (the containers' firewall enabled with docker), configuration; starts nothing
anvis-cutover rehearse                   import + read-only panel on loopback; checks; removes it all
anvis-cutover switch [-staff-env FILE]   the switch
anvis-cutover rollback                   the old panel back
anvis-cutover status
```

## Before the day

1. **Install** from a signed release (the GitHub release's download directory, or a directory
   with its files):

   ```
   anvis-cutover install https://github.com/shamshodbekdev/anvis-panel/releases/download/vX.Y.Z/
   ```

   The signature of `SHA256SUMS` is checked with `openssl` and the project's public key
   (carried by the script itself: no AnvisPanel program is trusted before it is verified), then
   the archive against it. Installs `anvisd`, `anvis-agent`, `anvisctl` into `/usr/sbin`, the
   user `anvis`, `/var/lib/anvis`, `/etc/anvis/{anvisd,agent}.env` (only when missing: the
   server's address and the previous panel's phpMyAdmin address are taken from its files) and
   the units `anvisd.service`, `anvis-agent.service` — neither enabled nor started.
   Installing a later release over an earlier one keeps both files; flags the agent gained
   since (`--ssh-socket`, `--mail-dir`, `--traffic-log`) are appended to `ANVIS_AGENT_ARGS` when missing.

   Review `/etc/anvis/anvisd.env` (docs/INSTALL.md lists the settings): name servers
   (`ANVIS_DNS_NS`), the ACME contact (`ANVIS_ACME_EMAIL`), extensions.

2. **Rehearse**, as often as wanted: the old panel's state is imported into a scratch database
   and served by `anvisd` on loopback, without the agent and without certificates — nothing on
   the node changes, the old panel keeps serving. The accounts must list through `/ispmgr`,
   and the log must stay free of errors. `ANVIS_REHEARSE_HOOK` runs a command against it
   (`ANVIS_URL`, `ANVIS_USER`, `ANVIS_PASSWORD`, `ANVIS_DB` set);
   `ANVIS_REHEARSE_HOOK=deploy/cutover/rehearse-diff.sh` compares it with the old panel field
   by field (`deploy/tools/shadow-diff.py`, through `mgrctl`, read-only) and the web server
   configuration AnvisPanel would write with the files the node runs
   (`deploy/tools/vhost-diff.py`). The field comparison prints masked shapes, never names or
   values; the web server comparison names the sites that differ (no secrets): keep its output
   on the server.

3. `anvis-cutover preflight` until it says `all good`.

4. `deploy/cutover/sites-check.py save /root/sites-before.json` just before the switch: every
   site nginx serves, asked on its own address over HTTP and HTTPS (status, type, size, PHP or
   gateway error text). The file names the sites: it is written for root only.

## The switch

`anvis-cutover switch -staff-env <the platform's env file>` (the file's `ISPMANAGER_USERNAME`
and `ISPMANAGER_PASSWORD` become an AnvisPanel staff account, so the platform signs in as
before; the password is never printed):

1. **Freeze.** root's crontab, the previous panel's nginx include for ACME challenges and the
   state of its web server are saved. Its cron jobs are commented out (its Let's Encrypt
   renewals and periodic tasks would wake it up), its web server (`ihttpd`) is stopped and
   disabled, its core is told to exit and made non-executable (every `mgrctl` call would start
   it again, and a core that starts writes its cron lines back; rollback restores the mode).
2. **Final import** into `/var/lib/anvis/anvis.db`.
3. **AnvisPanel takes the old address.** The previous panel's certificate is copied to
   `/etc/anvis/tls` (root only), nginx listens on the old panel's address and port with it
   (`/etc/nginx/conf.d/anvis-panel.conf`) and proxies to `anvisd`; ACME challenges come from
   `/var/lib/anvis/acme-challenge`. The agent and `anvisd` are enabled and started.
4. **Checked:** `anvisd` must answer on the old panel's address and port. If it does not — or
   anything before fails — the switch rolls itself back before it exits.

Clients keep their base URL, and customers' bookmarks and one-time login links keep working:
the address is the same, the program behind it is not.

`-public-url https://panel.example.com` gives the panel a name of its own as well: a browser
that opens the old address (a GET or HEAD with none of `out=`, `authinfo=`, `auth=`) is sent there
with its path and query (`301`), so bookmarks and one-time login links land on the new name;
programs — every POST, and every request naming `out=`, `authinfo=` or a session (`auth=`) — are answered on the old
address as before. Serve the new name with `deploy/cutover/public-site.conf` (its certificate
first, as the file says). Then run the platform's end-to-end
suites against it (temporary test accounts, removed afterwards).

AnvisPanel's own port is **1455** (`public-site.conf` listens there too, for programs and
browsers). Once the switch is final (`retire`), move every program from the old address:port
(1500) to `https://<new name>:1455`. A name behind a CDN (Cloudflare and the like do not pass
port 1455) is reached on the server directly: an `/etc/hosts` line on it, and
`extra_hosts: ["<name>:host-gateway"]` for containers. The old port logs who still calls it
(`/var/log/nginx/anvis-old-port.log`); `anvis-cutover old-port off` closes it, refused while
a program called it in the last hour (`-force` closes it anyway) or while AnvisPanel does not
answer on 1455. `old-port on` opens it again.

`deploy/cutover/sites-check.py compare /root/sites-before.json` after the switch, after
`mail` and `finish`, and after anything else that touches the sites: it names each site that
answers otherwise (a dynamic page may change within bounds, see `move-accounts.py`) and exits 1.
A site that differs is a reason to stop and look, and to roll back if the cause is the switch.

## Rollback

`anvis-cutover rollback` stops and disables AnvisPanel, removes its nginx site, puts root's
crontab and the challenge include back exactly as they were and starts the old panel. Changes
made through AnvisPanel since the switch stay on the node (a new site keeps serving) but are
not in the old panel's database: re-enter them there, or switch again. The rollback window
lasts as long as the old panel's licence.

## Afterwards

- The panel's own certificate is the copy of the old panel's (`/etc/anvis/tls`); `preflight`
  prints its end date and refuses one that ends within 30 days. anvisd renews it itself: every
  12 hours it asks the agent (`panel.cert.info`) whether it ends within 30 days, and then orders a
  new one for the same names through its ACME client (each name probed first) and installs it
  (`panel.cert.install`: nginx -t, the old files back if refused, nginx reloaded). A failure is
  retried in 3 hours (12 after a refusal of the CA). `ANVIS_PANEL_CERT_RENEW=off` stops it.
- `anvisctl update` installs later releases; `anvisctl backup` keeps the panel's state.
- The sites' traffic (`traff_used`) is counted from the log the previous panel's nginx include
  already writes (`/usr/local/mgr5/var/nginx.log`, `--traffic-log` in agent.env); its daemon no
  longer empties that file, the agent does. Before `/usr/local/mgr5` is removed, run
  `anvis-cutover finish`: with the agent stopped, every site's include writes
  `/var/log/nginx/anvis-traffic.log` instead (nginx -t first; refused, nothing changes), what the
  old log still holds is handed to the agent's next count, and `--traffic-log` follows. Lines a
  worker writes to the old file during nginx's reload, a second or so, are not counted. A rollback
  undoes it as well; `finish` a second time changes nothing.
- `finish` also moves the disabled-site page (copied to `/usr/share/anvis/disabled`, nginx and
  Apache includes), Apache's ACME alias (to `/var/lib/anvis/acme-challenge`) and proftpd's
  transfer log (`/var/log/proftpd/xferlog`), each file kept first for a rollback; nginx -t,
  httpd -t and proftpd -t decide, and a refusal puts the files back. Run again, it moves what
  is still left.
- `finish` then lists the configuration outside the sites that still reads files under
  `/usr/local/mgr5` (file and paths only; run it again after moving one). On an ISPmanager 6
  node expect: exim's delivery transport (`sbin/dovecot_lda`, the old panel's wrapper around
  Dovecot's LDA: every local delivery goes through it), the disabled-site page (`www/disabled/`,
  nginx and Apache), Apache's ACME alias (`www/letsencrypt/`), proftpd's transfer log
  (`var/xferlog`) and the request-limit page of its DDoS service (`tmp/ddos.sock`, its own unit).
  Each moves before the directory goes, the mail transport first.
- The mail transport without the old panel's wrapper (tested with exim 4 and Dovecot 2.3 in the
  agent's mail test, `agent/tests/mail_it.py`): exim refuses message data in a pipe's
  arguments, so the router, still root, takes the address as the key of `/etc/exim/passwd`
  (untainted) and the transport runs Dovecot's LDA as the account with it. Sieve, quota and the
  rest stay Dovecot's settings, as before.

  ```
  # router (the one with transport = dovecot_deliver_pipe), one line added
  address_data = ${lookup{$local_part@$domain}lsearch,ret=key{/etc/exim/passwd}}
  # transport dovecot_deliver_pipe, the command replaced
  command = "/usr/libexec/dovecot/dovecot-lda -d $address_data"
  ```

  `anvis-cutover mail` makes exactly this change: it keeps the current exim.conf first, has exim
  check the changed file (`exim -C … -bV`) before putting it in place, and reloads exim;
  `anvis-cutover mail undo` puts the kept file back. A configuration it does not recognise (not
  exactly one router with that transport) is left to be changed by hand. Tested with real exim
  and Dovecot: delivery through the wrapper, then directly (a mailbox and an alias), undo byte
  for byte, a refused configuration never installed. Check afterwards with `exim -bt <a
  mailbox>` and one message to a test mailbox.
- `anvis-cutover runtime` builds the accounts' image from `deploy/runtime` before any account
  moves into a container (Phase 4): `anvis-runtime:<time>`, the runtime checks against it, then
  the `latest` tag; a failed check leaves `latest` as it was.
- `anvis-cutover retire` is the point of no return, after switch, finish and mail: it refuses
  while exim still uses the old panel's wrapper or anything outside the sites still reads
  `/usr/local/mgr5`; it gives the request-limit page to nginx (429, the old file with the DDoS
  service's token kept root-only), stops and disables `ihttpd` and `ispmanager-ddos`, deletes
  the cron lines the switch commented out, takes the `ispmanager*`/`coremanager*` packages out
  of the package database without removing their files (the database kept first as
  `rpmdb-before-retire.tgz`), comments out CageFS mounts of the directory in
  `/etc/cagefs/cagefs.mp` (old copy kept) and moves the directory to
  `/usr/local/mgr5.retired-<time>`. A file nginx does not load is named, not counted.
  `rollback` refuses from then on.
- PHP-FPM per account, AnvisGuard enforcement and the CloudLinux conversion follow as their own
  steps (ROADMAP.md).
