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
 │ anvis-init (PID 1, the account's UID): supervises                          │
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
by CI from `deploy/runtime/Dockerfile`, signed with the release, pulled by `anvisctl update`.
AlmaLinux 9 base, with:

| What | Versions |
|---|---|
| PHP CLI + FPM (Remi) | 7.4, 8.0–8.5 (every version the sites use today; 5.6–7.3 are not built for EL9 and no site runs them), each with the extensions the sites use today (mysqli, pdo_mysql, pdo_pgsql, gd, imagick, intl, mbstring, opcache, redis, zip, sodium, ioncube where it exists …) |
| Python | 3.9 – 3.13 (venv, pip); gunicorn and uvicorn come from the account's venv |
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
| Reaching other accounts or host services over the network | Own network namespace on bridge `anvis-hosting` with inter-container traffic off; the host's ports blocked from it in `DOCKER-USER` except what is listed (DNS); databases only through their sockets |
| Sending spam | Outgoing port 25 closed; mail goes through the host's exim with the account's SMTP limits |
| A fork bomb, a stuck bot | `pids.max`; anvis-init restarts crashed apps with back-off and stops a crash loop |

Limits (the plan's fields, as with LVE):

| Plan field | Container |
|---|---|
| `limit_cl_cpu` (100 = one core) | `--cpus` |
| `limit_cl_pmem` (MB) | `--memory` = `--memory-swap` |
| `limit_cl_io` (KB/s) | `--device-read-bps` / `--device-write-bps` on the home's device |
| `limit_cl_nproc` | `--pids-limit` |
| `limit_cl_maxentryprocs` | PHP-FPM `pm.max_children` per pool |

Changed limits apply at once (`docker update`), without a restart.

## 4. Web traffic

- **PHP**: the host's Apache keeps the vhosts and `.htaccess`; a site's handler becomes
  `proxy:unix:/var/www/<account>/.anvis/run/php<ver>.sock|fcgi://localhost`. nginx in front as
  today. LSAPI goes away.
- **Python / Node.js sites**: the app listens on a unix socket in `.anvis/run/` (or a port inside
  the container); nginx proxies to it. WSGI through gunicorn, ASGI through uvicorn, Node directly.
  The panel offers a start command, the version, environment variables, a restart button and the
  app's log.
- **Apps without a site** (Telegram bots, workers, queues): the same, without a vhost.

## 5. SSH and SFTP

The host's sshd keeps root key-only. For accounts (group `anvis-ssh`):
`Match Group anvis-ssh` → `PasswordAuthentication yes`, `ForceCommand /usr/libexec/anvis/ssh-enter`,
no forwarding. `ssh-enter` hands its terminal to the agent over its socket (the agent checks the
caller's UID with `SO_PEERCRED`) and the agent runs the shell — or `sftp-server`, `scp`, `rsync`,
`git` from `SSH_ORIGINAL_COMMAND` — inside the account's container. Passwords are set in the
panel (hashes only reach the agent, as for every other password); fail2ban guards the port.

## 6. Databases and caches

- MySQL: per-account users as today; `MAX_USER_CONNECTIONS` from the plan.
- PostgreSQL: per-account roles and databases from the panel (`db.edit` with type PostgreSQL),
  `CONNECTION LIMIT` from the plan, `pg_hba` allowing each role only its own databases.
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
