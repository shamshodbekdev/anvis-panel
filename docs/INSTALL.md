# Installing AnvisPanel

AnvisPanel installs on a fresh server with one command and is free to use on any number of
servers. Nothing to register, no licence key.

```sh
curl -fsSL https://raw.githubusercontent.com/shamshodbekdev/anvis-panel/main/deploy/install.sh | bash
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

1. **Checks** the system: AlmaLinux or Rocky Linux 9 on x86_64, at least 1 GB of memory, ports
   80, 443 and 1500 free, no other control panel installed, a host name that is a full domain
   name. It stops with a clear message instead of guessing, before it changes anything.
2. **Fetches the release** (the latest from GitHub, or `--release`) and checks the signature of
   its checksum list with the project's Ed25519 key carried in the script, then each file
   against its checksum. A release the key did not sign changes nothing on the server.
3. **Installs the stack** from the distribution's repositories: nginx in front, Apache httpd
   behind it on 127.0.0.1:8080, PHP-FPM, MariaDB (or MySQL with `--db mysql`), fail2ban (EPEL),
   in the layout the agent manages (`/etc/nginx/vhosts`, `/etc/httpd/conf/vhosts`, …). With
   SELinux enforcing it lets nginx reach the panel and Apache on loopback.
   Every site's logs rotate daily, kept 10 days (`/etc/logrotate.d/web/<site>`, written by the
   agent; `/etc/logrotate.conf` includes the directory).
4. **Installs AnvisPanel**: `anvisd`, `anvis-agent` and `anvisctl` into `/usr/sbin`, the
   `anvis` system user, the systemd units, `/etc/anvis/{anvisd,agent}.env`, and the panel's
   nginx site on port 1500. Its certificate is self-signed for a week: as soon as the host name
   points to the server, the panel orders one from Let's Encrypt and renews it by itself.
5. **Makes the first administrator**, `admin`, with a random password kept in
   `/root/anvis-admin-password` (0600), starts everything and prints the panel's address.

Run again, it changes nothing that is already in place (the settings, the certificate and the
administrator are kept). The first sign-in opens the **setup wizard**: the server's name, name
servers and the first hosting plan. Everything can be changed later in the panel.

## Options

```
install.sh [--hostname panel.example.com] [--db mariadb|mysql] [--yes]
           [--release DIR|URL] [--pubkey KEY]
```

`--yes` (or `--unattended`) skips the question. `--release` installs a given release (a
directory, or a `…/releases/download/vX.Y.Z/` address); `--pubkey` is for tests with their own
key. An existing ISPmanager server moves with `anvis-cutover` instead ([CUTOVER.md](CUTOVER.md)).
Mail, DNS and FTP servers, several PHP versions and Ubuntu/Debian are not installed by the
script yet.

The installer is tested on every change (`deploy/tools/install-it.sh`): a fresh Rocky Linux 9
container, a release signed with a throw-away key; it checks the refusals, the install, that the
administrator signs in and makes an account through the agent, and that a second run is harmless.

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
