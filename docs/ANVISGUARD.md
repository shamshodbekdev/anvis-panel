# AnvisGuard — account isolation without CloudLinux

> Since 2026-12-19 accounts are isolated in containers ([HOSTING-CONTAINERS.md](HOSTING-CONTAINERS.md)):
> the limits below apply to an account's container; the chroot jails of §2.2 are not built.

AnvisGuard is AnvisPanel's resource-limit and isolation layer. It replaces the CloudLinux
features the platform relies on — LVE, CageFS, MySQL Governor, alt-php with LSAPI — using only
upstream Linux mechanisms: cgroups v2, systemd sandboxing, PHP-FPM, XFS quotas and MySQL's own
per-user limits. It needs no licence and no custom kernel.

## 1. What the platform uses today

Measured on the hosting node (December 2026):

| CloudLinux feature | Used for | Today |
|---|---|---|
| LVE | per-account CPU, memory, IO, processes, concurrent entries | limits per plan, e.g. nano 50% CPU / 512 MB / 512 KB/s / 30 procs / EP 8 … ultimate 250% / 4 GB / 8 MB/s / 200 / EP 50 |
| CageFS | each account sees its own virtual file system | enabled for every account (all accounts have SSH with `/bin/bash`) |
| MySQL Governor | per-account MySQL CPU and IO throttling | active, default 100/90/80/70 % CPU, 50/40/30/20 MB/s |
| alt-php + mod_lsapi | PHP 5.6 – 8.3 per site | `/opt/alt/php56` … `/opt/alt/php83` |

## 2. Mapping

### 2.1 LVE → cgroups v2 slice per account

Every account gets a systemd slice, `anvis-<account>.slice`. Everything that runs on the
account's behalf — its PHP-FPM pool, its cron jobs, its SSH/SFTP session — runs inside it.

| LVE limit | Preset field | cgroups v2 / systemd property |
|---|---|---|
| SPEED (CPU %, 100 = one core) | `limit_cl_cpu` | `CPUQuota=<n>%` |
| PMEM (MB) | `limit_cl_pmem` | `MemoryMax=<n>M`, `MemoryHigh=` 90 % of it (throttle before OOM), `MemorySwapMax=0` |
| IO (KB/s) | `limit_cl_io` | `IOReadBandwidthMax=` / `IOWriteBandwidthMax=<dev> <n>K` |
| IOPS | — | `IOReadIOPSMax=` / `IOWriteIOPSMax=` |
| NPROC | `limit_cl_nproc` | `TasksMax=<n>` |
| EP (entry processes) | `limit_cl_maxentryprocs` | PHP-FPM `pm.max_children=<n>` for the account's pool; excess requests queue, then get 508 like LVE |

Limits are applied live with `systemctl set-property` (no restart). Usage is read from the
cgroup files (`cpu.stat`, `memory.current`, `memory.events`, `io.stat`, `pids.current`) and
exposed in the panel and to `hosting-service`, like `lveinfo` today. A sampler stores
one-minute aggregates and records limit hits (`memory.events: high/max`, CPU throttling).

### 2.2 CageFS → systemd sandboxing + file-system hardening

| Threat CageFS covers | AnvisGuard |
|---|---|
| PHP reading other accounts' files | One PHP-FPM master per account (`anvis-php@<account>.service`) running as the account's UID with `ProtectSystem=strict`, `ProtectHome=tmpfs` + `BindPaths=/var/www/<account>`, `PrivateTmp=yes`, `NoNewPrivileges=yes`, `RestrictSUIDSGID=yes`, `ProtectKernel*=yes`, `RestrictNamespaces=yes`, `SystemCallFilter=@system-service`; plus `open_basedir` |
| Seeing other users' processes | `/proc` mounted with `hidepid=invisible` (monitoring group exempt) |
| Symlink attacks between accounts | `fs.protected_symlinks=1`, `fs.protected_hardlinks=1`; nginx `disable_symlinks if_not_owner` (already set); Apache `SymLinksIfOwnerMatch` |
| Listing `/etc/passwd`, other homes | homes `0710 <account>:nginx-group`; SSH accounts jailed (below) |
| Shared `/tmp` | `PrivateTmp` for PHP; per-account tmp for SSH/cron |

**SSH.** Every account currently has a shell. AnvisGuard keeps shell access, jailed:
`sshd` `Match Group anvis-users` with `ChrootDirectory /var/jail/<account>` — a minimal root
built from a curated set of binaries (bash, coreutils, git, php-cli, mysql client, composer,
rsync, unzip …) with the account's home bind-mounted — and the session placed in the account's
slice by `pam_systemd`. Plans without SSH get SFTP only (`ForceCommand internal-sftp`).

### 2.3 MySQL Governor → MySQL per-user limits + watchdog

- Per account user: `MAX_USER_CONNECTIONS` (from the plan), `MAX_QUERIES_PER_HOUR` (generous,
  abuse cap).
- `anvis-dbwatch`: samples `performance_schema` per user every few seconds; a query running
  longer than the plan's limit is killed (`KILL QUERY`), a user over its CPU share is moved to a
  low-priority MySQL resource group (`THREAD_PRIORITY`) until it calms down. Every action logged.
- `xosting.release_mysql` keeps its meaning: kill the account's connections, lift restrictions.

### 2.4 alt-php + LSAPI → PHP-FPM per account

- PHP 5.6 – 8.4 from the Remi repository (`/opt/remi/phpXX`), FPM only.
- One pool per account (not per site) inside the account's slice; the site's PHP version
  selects which `phpXX-fpm` binary runs the account's pool for that site
  (`anvis-php@<account>-<ver>.service` when an account uses more than one version).
- Apache: `SetHandler "proxy:unix:/run/anvis/php/<account>-<ver>.sock|fcgi://localhost"` —
  `.htaccess` keeps working. Per-site `php.ini` overrides become pool `php_admin_value`s.
- Migration is per account: render the FPM config, switch the vhost, test the site's HTTP
  status and a PHP probe, roll back to LSAPI on failure. Canary account first.

## 3. Rollout

1. **Observe** (CloudLinux still active): slices created, PHP still on LSAPI; AnvisGuard only
   measures and reports what it would enforce. Compares its numbers with `lveinfo`.
2. **PHP-FPM** per account (still on CloudLinux kernel): canary, then all accounts.
3. **Conversion** to AlmaLinux 9 in a maintenance window, server snapshot first. After the
   reboot: cgroups v2 unified hierarchy, AnvisGuard switches to enforce, CageFS/LVE packages
   removed, the MySQL Governor build replaced by upstream MySQL of the same major version.
4. **Verify**: limits hit on a test account (CPU burner, memory hog, fork bomb, IO flood) are
   contained; other accounts unaffected; the platform's e2e suites green.

### 3.1 Observe mode in the panel (built, milestone 8)

- The agent's `guard.usage` reads every process in `/proc` (stat, status, io) and sums
  them per hosting account: processes, resident memory, CPU ticks, storage bytes. It works
  on any kernel — the CloudLinux node included — and changes nothing.
- anvisd samples once a minute, turns counters into rates (CPU as % of one core, IO as
  KB/s) and stores one row per account per minute for a week, marked with the plan limits
  it was above. CPU and IO of processes that ended between two samples are not counted
  (their counters leave `/proc` with them), so observe mode reads low on short-lived
  bursts; cgroup counters in enforce mode do not have that gap.
- The panel shows each account's use against its plan, the last day's peaks and the
  minutes above a limit, and the exact properties enforcement would set
  (`anvisguard`, `anvisguard.history`, `userstat`).

## 4. Requirements

- Linux with the cgroups v2 unified hierarchy (AlmaLinux 9 default; CloudLinux 9 runs hybrid
  v1 today, which is why enforcement waits for the conversion).
- systemd ≥ 250, XFS with `usrquota,grpquota` (already mounted so).
