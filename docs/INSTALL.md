# Installing AnvisPanel

AnvisPanel installs on a fresh server with one command and is free to use on any number of
servers. Nothing to register, no licence key.

```sh
curl -fsSL https://raw.githubusercontent.com/shamshodbekdev/anvis-panel/main/deploy/install.sh | sh
```

## Supported systems

| System | Status |
|---|---|
| AlmaLinux 9, Rocky Linux 9 (x86_64) | primary target |
| CloudLinux 9 | supported (existing servers; adopt mode) |
| Ubuntu 24.04 LTS, Debian 12 | planned |

Requirements: 64-bit, 1 vCPU, 1 GB RAM (2 GB recommended), 10 GB disk, a public IPv4 address,
and a hostname that resolves to it (for the panel's own certificate). An XFS or ext4 file system
with quotas enabled is used for disk limits; the installer enables them when it can.

## What the installer does

1. **Checks** the system: OS and version, architecture, memory, free ports (80, 443, 25, 53, …),
   that no other control panel is installed. It stops with a clear message instead of guessing.
2. **Installs the stack** from the distribution's and well-known upstream repositories: nginx,
   Apache httpd, PHP-FPM builds (several versions), MariaDB or MySQL, exim + dovecot, PowerDNS,
   proftpd, certbot-free ACME (built in), fail2ban. Each component can be skipped
   (`--without mail,dns`).
3. **Installs AnvisPanel**: the `anvisd` and `anvis-agent` binaries (checksummed, signed
   release), the `anvis` system user, systemd units, the panel's nginx site.
4. **Configures** the services in AnvisPanel's layout and AnvisGuard (cgroups v2 slices).
5. **Starts** everything and prints the panel URL and a one-time setup link.

The first visit to the setup link opens the **setup wizard**: administrator account (+ TOTP),
server name and IP addresses, name servers, default PHP version, the first hosting plan, and the
acceptance of the licence terms. Everything can be changed later in the panel.

## Options

```
install.sh [--hostname panel.example.com] [--without mail,dns,ftp] [--db mariadb|mysql]
           [--php 8.1,8.2,8.3,8.4] [--adopt ispmanager] [--unattended --admin-email …]
```

`--adopt ispmanager` installs next to an existing ISPmanager 6 server, imports its state
(accounts, sites, certificates, mail, databases, DNS) and keeps the existing file layout, so
sites keep serving. The old panel can then be stopped.

## Updates and removal

```
anvisctl update -check          # is there a newer release?
anvisctl update                 # install the latest release
anvisctl update -version v1.2.0 # a given one
anvisctl backup                 # the panel's own state, into /var/lib/anvis/backups
anvisctl restore <file>         # put a backup back
```

`anvisctl update` downloads `SHA256SUMS` and its signature from the project's GitHub release
and checks the signature with the Ed25519 key built into `anvisctl` before it trusts anything;
then the archive against its checksum, and that the new `anvisd` names the version it claims.
Only then does it change the server:

1. a backup (as `anvisctl backup`);
2. the three programs (`anvisd`, `anvis-agent`, `anvisctl`) are swapped in place, the current
   ones kept as `*.prev`;
3. `anvis-agent`, then `anvisd` restart; `anvisd` migrates its database on start;
4. the panel must answer on its health address with the new version within 90 seconds —
   otherwise the previous programs and the database from the backup are put back and restarted.

nginx, Apache, PHP, mail, DNS, FTP and MySQL keep running throughout: hosted sites do not
notice an update.

A backup (`anvis-<time>-<version>.tar.gz`, 0600) holds a consistent copy of the database taken
while the panel runs, the files of `/etc/anvis` and the ACME account key, with a manifest of
checksums; the newest 20 are kept. It holds password hashes and two-factor secrets: keep copies
where only root can read them. `anvisctl restore` checks every checksum first, stops the panel,
keeps the current database next to it (`anvis.db.pre-restore-<time>`) and starts the panel
again.

Releases are built by CI from a `vX.Y.Z` tag (`.github/workflows/release.yml`); the key's
private half exists only as a CI secret and with the maintainer. `anvisctl release-verify
<directory>` checks downloaded release files by hand.

Uninstalling removes the panel; hosted sites, mail and databases are left in place.
