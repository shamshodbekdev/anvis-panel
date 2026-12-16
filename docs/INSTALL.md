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

- `anvisctl update` — downloads the next release, verifies the signature, migrates the store
  (with an automatic backup first) and restarts with zero downtime for hosted sites.
- `anvisctl backup` / `anvisctl restore` — the panel's own state.
- Uninstalling removes the panel; hosted sites, mail and databases are left in place.
