# Hosting in containers — one isolated container per account

Agreed 2026-12-19. This replaces CloudLinux (LVE, CageFS, alt-php/LSAPI, its Python and Node.js
selectors) with upstream pieces only: Docker (containerd + runc), cgroups, PHP-FPM, and the
AnvisPanel agent. It supersedes the chroot jails of [ANVISGUARD.md](ANVISGUARD.md) §2.2: the
limits of §2.1 stay, applied to the container instead of a systemd slice.

Goals:

- every account runs **all** of its code — PHP of any version, Python, Node.js, Go, Ruby, Perl,
  Telegram bots and other long-running programs, cron jobs, its SSH and SFTP sessions — inside its
  own container, with its plan's CPU, memory, IO and process limits;
- an account can never reach the host, the host's resources beyond its limits, or another
  account: not their files, processes, sockets or network;
- SSH with a password (set in the panel) and SFTP for every account that has shell in its plan;
- no licence, no custom kernel; sites keep their addresses, files and databases.

## 1. The picture

```
            internet
               │
        nginx (host) ── static files, TLS, ACME ──────────────┐
               │                                              │
        Apache (host, .htaccess) ── proxy_fcgi ─► unix socket │ reverse proxy ─► app socket/port
               │                                              │
 ┌─────────────┴──────────── container  anvis-<account> ──────┴──────────────┐
 │ user = the account's UID, no capabilities, no-new-privileges, seccomp,     │
 │ read-only image, private /tmp, own PID and network namespace              │
 │                                                                           │
 │ anvis-init (under tini, the account's UID): supervises                     │
 │   php-fpm 7.4 … 8.5   (only the versions the account's sites use)        │
 │   apps: gunicorn / uvicorn / node / pm2-style processes, bots            │
 │   cron (the account's crontab)                                           │
 │   redis-server (optional, unix socket in the home)                       │
 │ SSH / SFTP sessions are executed in here by the agent                    │
 │                                                                           │
 │ /var/www/<account>   bind mount (the only writable place besides /tmp)    │
 │ /run/mysqld, /run/postgresql   host database sockets                      │
 └───────────────────────────────────────────────────────────────────────────┘
        MySQL / MariaDB · PostgreSQL · exim (host, per-account users and limits)
```

## 2. The image: `anvis-runtime`

One image for every account (its layers are shared: on disk once, whatever the number of accounts), built
from `deploy/runtime/Dockerfile` on the node by `anvis-cutover runtime`: tagged with the time,
checked by `runtime-it` as an account gets it, and only then made `anvis-runtime:latest`, the
agent's default (`--runtime-image`). The base comes from `mirror.gcr.io`. A registry with the
signed image is for when there is more than one node.
AlmaLinux 9 base, with:

| What | Versions |
|---|---|
| PHP CLI + FPM (Remi) | 7.4, 8.0–8.5 (every version the sites use today; 5.6–7.3 are not built for EL9 and no site runs them), each with the extensions the sites use today (mysqli, pdo_mysql, pdo_pgsql, gd, imagick, intl, mbstring, opcache, redis, zip, sodium, ioncube where it exists …) |
| Python | 3.9, 3.11, 3.12, 3.14 (venv, pip); gunicorn and uvicorn come from the account's venv |
| Node.js | 18, 20, 22, 24 with npm, yarn, pnpm (corepack); pm2 works, but apps are supervised by anvis-init so they survive restarts without it |
| Others | Go, Ruby, Perl, git, composer, wp-cli, sqlite, mysql and psql clients, redis-server, rsync, unzip, ffmpeg, ImageMagick, nano, vim |

The version of a site or app is chosen in the panel, and `python3`, `node`, `php` in the shell
follow the account's defaults (`/var/www/<account>/.anvis/env`), changeable with `anvis-use php 8.3`.

## 3. Isolation

| Threat | Barrier |
|---|---|
| Reading another account's files | Their homes are not in this container's mount namespace at all |
| Seeing or signalling other processes | Own PID namespace |
| Root inside the container | Everything runs as the account's UID; `--cap-drop ALL`, `no-new-privileges`, no setuid binaries in the image, read-only root file system |
| Kernel attack surface | Docker's seccomp profile; no `/dev` beyond the defaults; no Docker socket |
| Using the host's CPU / memory / disk IO / processes | cgroup limits from the plan (table below), swap off, OOM inside the container only |
| Filling the disk | XFS project quota on the home (as today, inodes too); `/tmp` a size-limited tmpfs counted in memory |
| Reaching other accounts or host services over the network | Own network namespace on the `anvis-hosting` network (bridge `anvis0`) with inter-container traffic off; `deploy/firewall/anvis-firewall` (unit `anvis-firewall.service`, after Docker): nothing on the host from the bridge (`INPUT` → `ANVIS-IN`), no SMTP to the world on port 25 and no metadata address (`DOCKER-USER` → `ANVIS-FWD`); databases only through their sockets; Docker's own DNS answers inside the namespace. Tested in a throw-away namespace (`make firewall-it`) |
| Sending spam | Outgoing port 25 closed; mail goes through the host's exim with the account's SMTP limits: the image's `sendmail` (PHP's `mail()`, cron, scripts) is `anvis-sendmail`, which hands the message to the agent's mail gate (`--mail-dir /run/anvis-mail`, mounted read-only into every container). The agent takes the account from the socket's peer credentials and runs the host's sendmail as that account, with only `-t`, `-i`, `-f`/`-r`, `-F` and recipients let through (at most 100), a message of at most 30 MiB, five at once per account. Tested in `container-it` |
| A fork bomb, a stuck bot | `pids.max`; anvis-init restarts crashed apps with back-off and stops a crash loop |
| Learning what the server is (its CPUs, memory, uptime, hardware, that it is a virtual machine) | The account sees its plan, not the machine: `/proc/meminfo`, `stat`, `uptime`, `loadavg`, `diskstats` and `swaps` come from LXCFS (`--enable-cfs --enable-loadavg`, set up by `anvis-cutover runtime`), so `free`, `top` and `uptime` show the container's memory limit, CPU time and age; `/proc/cpuinfo` is the agent's own per container — as many processors as the CPU limit, the model without the virtual machine's words, no `hypervisor` flag — and `OMP_NUM_THREADS` is that number (`nproc`, OpenMP); the DMI identity, block devices, virtio and PCI buses in `/sys` are covered by empty read-only tmpfs. Left: the `CPUID` instruction (what `lscpu` calls "Hypervisor vendor") and the device names in `/proc/mounts` cannot be hidden from a program |

Limits (the plan's fields, as with LVE):

| Plan field | Container |
|---|---|
| `limit_cl_cpu` (100 = one core) | `--cpus` |
| `limit_cl_pmem` (MB) | `--memory` = `--memory-swap` |
| `limit_cl_io` (KB/s) | `--device-read-bps` / `--device-write-bps` on the home's device |
| `limit_cl_nproc` | `--pids-limit` |
| `limit_cl_maxentryprocs` | PHP-FPM `pm.max_children` per pool |

Changed limits apply at once (`docker update`), without a restart; a CPU limit with a different number of whole processors makes the container again, so that its `/proc/cpuinfo` and `OMP_NUM_THREADS` count them.

### What runs in the container: anvis-init

`container.apps` writes `<state>/<account>/apps.json` (root's; the container sees it read-only at
`/etc/anvis/account/`) and asks the running `anvis-init` to reload:

```json
{"php": ["8.3", "7.4"], "php_max_children": 8,
 "redis": {"enabled": true, "maxmemory_mb": 64},
 "apps": [{"name": "bot", "command": "python bot.py", "cwd": "/var/www/u1/data/www/bot",
           "python": "3.12", "env": {"TZ": "Asia/Tashkent"}},
          {"name": "web", "command": "node server.js", "node": "22", "socket": true}]}
```

- one PHP-FPM master per version, its pool on `~/.anvis/run/php<ver>.sock` (`~/.anvis/run` is
  0711: the web server reaches the sockets, nobody lists them);
- each app under `bash -c "exec <command>"` with its Python or Node.js first on `PATH`; a site's
  app listens on `$ANVIS_SOCKET` (`~/.anvis/run/<name>.sock`);
- a stopped program starts again, after 1, 2, 4 … 60 s if it keeps failing; a program that ran
  a minute starts the count afresh;
- logs in `~/logs/apps/<name>.log`, rotated at 10 MB;
- `anvis-init ctl status | restart <name> | reload` inside; `container.apps.status` and
  `container.app.restart` from the panel.

## 4. Web traffic

- **PHP**: the host's Apache keeps the vhosts and `.htaccess`; a moved account's sites get the
  handler `container` — `proxy:unix:/var/www/<account>/data/.anvis/run/php<ver>.sock|fcgi://localhost`
  (a `native` site: 8.3), whatever their old mode. nginx in front as today. LSAPI goes away.
- **Python / Node.js sites**: the app (with `socket` and the site's `domain`) listens on
  `$ANVIS_SOCKET` = `~/.anvis/run/<app>.sock`; the site's backend becomes `container_app` and nginx
  proxies to that socket. Stopped or unlinked, the site is PHP or files again. WSGI through gunicorn, ASGI through uvicorn, Node directly.
  The panel offers a start command, the version, environment variables, a restart button and the
  app's log.
- **Apps without a site** (Telegram bots, workers, queues): the same, without a vhost.

## 5. SSH and SFTP

The host's sshd keeps its own rules for root and everyone else (root key-only). Accounts whose
plan has shell access are in the group `anvis-ssh` (`ssh.access`), and
[`deploy/ssh/anvis-ssh.conf`](../deploy/ssh/anvis-ssh.conf) (installed in `sshd_config.d`) lets
them sign in with the password set in the panel, or a key, with
`ForceCommand /usr/sbin/anvis-agent ssh-enter` and no forwarding of any kind. Cron jobs of an account in its container run there the same way: the agent writes
`SHELL=/usr/libexec/anvis/cron-shell` into its crontab (a link to the agent, made when it starts;
a job line always begins with its schedule, so a job cannot set SHELL again), and cronie's
`cron-shell -c COMMAND` hands the job to the gate (its own count, 20 at once, and not logged when
it ran). An account in its
container has CageFS off (sshd would run the gate inside the cage, where it is not); leaving the
container turns it on again as the plan says. A server can send every other non-administrator
through the same gate with a second `Match User *,!root,!<admins>` block: the gate refuses an
account whose container is not running, so no hosting account gets a shell on the host.

`ssh-enter` runs as the account. It connects to the agent's gate socket `/run/anvis/ssh.sock`
(0666: anyone may knock) and hands over its stdin, stdout and stderr — the session's terminal
or pipes — with `SCM_RIGHTS`, with the command asked for (`SSH_ORIGINAL_COMMAND`). The agent:

- takes the account from the socket's peer credentials (`SO_PEERCRED`), never from the request;
  a uid that is not a managed account gets nothing;
- refuses when the account's container is not running (suspended, being moved), and past 10
  sessions at once;
- runs `docker exec` in the account's container, as the account, in its home: `bash -l`, or
  `bash -l -c <command>` (scp, rsync, git …); SFTP, whatever the host calls it
  (`internal-sftp`, `/usr/libexec/openssh/sftp-server`), is the container's `sftp-server`,
  started directly so that nothing a login profile prints can break it;
- passes a resized window on (`ssh-enter` sends `winch`, docker reads the size from the
  terminal) and returns the exit status.

The container has its own `/etc/passwd` and `/etc/group` (root and the account only), so the
account is known by its name there. fail2ban guards the port. Sessions end when the agent
restarts (an update).

Tested end to end in `agent/tests/container-it.sh`: sshd with the drop-in, password sign-in,
a terminal and its resize, exit status, SFTP, rsync, no forwarding, a host user who is no
account, a suspended account, access taken away.

## 6. Databases and caches

- MySQL: per-account users as today; the plan's limits as MySQL's own `MAX_USER_CONNECTIONS`,
  `MAX_QUERIES_PER_HOUR` … (`db.limits`), and a watchdog for long statements (`ANVIS_MYSQL_QUERY_LIMIT`), in
  place of CloudLinux's MySQL Governor.
- PostgreSQL: per-account roles and databases from the panel (`db.edit` with `server=PostgreSQL`,
  agent `pg.*`): SCRAM verifiers only, `CONNECTION LIMIT` from the plan, each database closed to
  PUBLIC (and the server's own `postgres`/`template1` too), so a role reaches only the databases it
  was given; `NOLOGIN` while the account is suspended. Tested against a real server
  (`agent/tests/pg_it.py`). The containers reach it through `/run/postgresql` (read-only mount).
- Redis: per account, `redis-server` inside the container on a unix socket in the home, memory
  capped; never shared between accounts.
- SQLite: a file in the home.

## 7. Moving off CloudLinux

| Step | When | Undo |
|---|---|---|
| Image, agent operations, SSH gateway, panel pages; tested in CI on Rocky Linux 9 | Dec 19–23 | — |
| On the live node, beside CloudLinux: a test account in a container (cgroup v1 works for every limit above) | Dec 22–23 | remove it |
| AnvisPanel cut-over (CUTOVER.md) | Dec 24–25, on the owner's word | `anvis-cutover rollback` |
| Accounts move to containers one by one (canary first): PHP from LSAPI to FPM in the container, apps, cron, SSH; site checks after each | Dec 25–27 | per account, back to LSAPI |
| CloudLinux → AlmaLinux 9 (provider snapshot first, maintenance window, reboot to the AlmaLinux kernel: cgroup v2) | before Dec 28, on the owner's word | the snapshot |

Every step changes the node first and keeps the old way working until the new one is checked.
