<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/anvispanel-wordmark-dark.svg">
    <img src="docs/brand/anvispanel-wordmark.svg" alt="AnvisPanel" width="320">
  </picture>
</p>

# AnvisPanel

[![ci](https://github.com/shamshodbekdev/anvis-panel/actions/workflows/ci.yml/badge.svg)](https://github.com/shamshodbekdev/anvis-panel/actions/workflows/ci.yml)
[![licence: AGPL-3.0](https://img.shields.io/badge/licence-AGPL--3.0-blue.svg)](LICENSE)

**A free, self-hosted web-hosting control panel for any Linux server.** AnvisPanel manages
hosting accounts end to end — sites, PHP, SSL, mail, DNS, databases, FTP, files and cron — and
isolates accounts from each other with cgroups v2 (AnvisGuard) instead of a commercial kernel.
Install it on a fresh server with one command, the way you would install a commercial panel, and
pay nothing: no licence keys, no per-account fees, no phone-home.

It grows with the business: one server runs everything in a single binary with an embedded
database; a fleet of servers is managed from one control plane, with the panel itself running as
several stateless replicas over PostgreSQL (see [docs/SCALING.md](docs/SCALING.md)).

It can also replace a licensed panel **in place**: it speaks the ISPmanager 6 HTTP API on
`/ispmgr` and imports the panel's state, so existing billing and provisioning integrations
switch over by changing one URL, and live sites keep serving through the move. Its first
production deployment is [xosting.net](https://xosting.net) (anvis.xosting.net).

```sh
# on a fresh AlmaLinux / Rocky Linux 9 server, as root   (installer: see docs/INSTALL.md)
curl -fsSL https://raw.githubusercontent.com/shamshodbekdev/anvis-panel/main/deploy/install.sh | bash
```

| | |
|---|---|
| **Control plane** | Go — `anvisd`: one static binary, no CGO; UI, REST API, `/ispmgr`, jobs |
| **Node agent** | Rust — `anvis-agent`: the only root process; memory-safe, ~750 KB static binary |
| **Tooling** | Python — shadow diff against the live panel, integration tests |
| **Store** | SQLite (WAL) — the panel keeps working when MySQL, which it manages, does not |
| **Frontend** | React + TypeScript (Vite), embedded in `anvisd` |
| **Privilege model** | unprivileged API daemon + minimal root agent with a closed, typed operation set |
| **Isolation** | AnvisGuard: cgroups v2 slices, systemd-sandboxed PHP-FPM per account, XFS quotas |
| **Compatibility** | ISPmanager 6 wire protocol, verified with the real clients' own decoders |

---

## Why

A shared-hosting business pays two licences per server: the control panel and CloudLinux. For a
small provider they are the largest fixed cost. Everything they do is built on open Linux
mechanisms; AnvisPanel puts those together behind a panel that the platform owns, without
changing how customers, the billing system or the mobile panel work.

## Architecture

```
  browsers ──► nginx (TLS) ──► anvisd ─────────────► anvis-agent (root) ──► nginx · Apache · PHP-FPM
                                │  UI · REST API          typed RPC           exim · dovecot · PowerDNS
  hosting-service ─► /ispmgr ───┤  sessions · jobs        over a unix         MySQL · proftpd · ACME
  mobile panel ────► /ispmgr ───┘  SQLite · audit log     socket              quotas · cgroups v2
```

Full design: **[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)** ·
compatibility contract: **[docs/ISPMGR-COMPAT.md](docs/ISPMGR-COMPAT.md)** ·
isolation without CloudLinux: **[docs/ANVISGUARD.md](docs/ANVISGUARD.md)** ·
plan and dates: **[docs/ROADMAP.md](docs/ROADMAP.md)** ·
leaving ISPmanager and CloudLinux: **[docs/RETIREMENT.md](docs/RETIREMENT.md)**

## Status

| Area | State |
|---|---|
| `/ispmgr` wire protocol — request parsing, document encoding, errors, `su` delegation, auth ordering | ✅ done, 92 % test coverage, verified with both real clients |
| Store + importer | ✅ done (day 2) |
| Accounts, presets, resellers, quotas | ✅ done (day 3) |
| Sites, SSL (ACME) | ✅ done (day 4) |
| Mail, databases, FTP, phpMyAdmin sign-in | ✅ done (day 5) |
| File manager (as the account), cron, one-time login | ✅ done (day 6) |
| Panel UI: shell, sign-in with two-factor codes, dashboards, accounts, sites, SSL, journal | ✅ done (day 7), tested in Chromium in CI |
| Panel UI: mail, DNS, databases, FTP, files, cron, plans, resellers, branding, first-run setup; Uzbek, Russian, English | ✅ done (day 8), tested in Chromium in CI |
| DNS zones (PowerDNS), resellers with totals, per-reseller branding | ✅ done (day 8) |
| AnvisGuard | observe mode ✅ (day 8): use per account against the plan, history, what enforcement would set; enforcement after cut-over |
| Shadow run: the hosting service's live build and the mobile panel against a real node; field-by-field diff against the live panel | ✅ done (day 9) |
| `anvisctl update` / `backup` / `restore`; releases built and signed (Ed25519) by CI | ✅ done (day 9), update with rollback tested on a real installation in CI |

## Compatibility, proven

Two clients use the panel API today: a Python service (`httpx`) and a Go mobile backend. Their
response decoders are reproduced in [`clientcompat_test.go`](internal/compat/ispmgr/clientcompat_test.go)
and every document AnvisPanel produces is checked through both. On top of that, the real clients
are run against a live `anvisd`:

```
hosting-service  user (list_users)  -> ISPManagerError code='auth' obj='badpassword'
mobile panel     webdomain          -> ispmanager: auth: Invalid username or password  IsType(auth)=true
```

Beyond the decoders, the platform's own programs run against a disposable node
([shadow run](deploy/shadow/)): the hosting service's live build with its provisioning,
certificate and lifecycle code (before every push), and the mobile panel built from its
source through every section of its API (also in CI) — 149 checks.

The error document is compared with a sample captured from the panel being replaced
([`testdata/`](internal/compat/ispmgr/testdata)). Field-name references of the live panel's
answers (names only, no values) are kept in [`docs/compat/`](docs/compat).

## Security

- `anvisd` runs as an unprivileged user and refuses to listen beyond loopback unless told to.
- Privileged work goes through `anvis-agent`: a closed list of operations with typed arguments;
  external tools run with fixed argument vectors, never through a shell.
- File access happens in a child process that has dropped to the account's UID.
- The function list cannot be probed anonymously (unknown and known functions answer alike).
- Internal errors are opaque to callers; details go to the log with secrets redacted.
- Every mutation lands in an append-only audit log.

## Build and test

```sh
make test      # gofmt check, go vet, race-enabled tests
make build     # static binaries in .bin/ (anvisd, anvisctl)
make run       # anvisd on 127.0.0.1:1600
```

Without a local Go toolchain, `make docker-test` runs the same checks in `golang:1.27`.

## Repository layout (target — filled in milestone by milestone)

```
cmd/anvisd/              panel daemon
cmd/anvisctl/            backups, signed updates with rollback
internal/compat/ispmgr/  ISPmanager 6 wire protocol: parser, encoder, dispatcher, auth ordering
internal/store/          SQLite store and migrations
internal/importer/       state import from the previous panel
internal/engine/         system drivers (users, web, PHP, mail, DNS, DB, FTP, SSL, cron, limits)
internal/auth/           sessions, passwords, TOTP, one-time keys
internal/jobs/           persistent job queue
internal/audit/          audit log
web/                     panel UI
deploy/                  systemd units, cut-over tool (docs/CUTOVER.md), test nodes
docs/                    design documents
```

## Licence

AnvisPanel is free software: **free to install on any server, free to use, free forever.**

Copyright © 2026 Shamshodbek, xosting.net. Licensed under the
[GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0-or-later): you may use, study,
modify and share it; if you run a modified version as a service, you share your changes under
the same licence. The name and logo are covered by the [trademark policy](TRADEMARKS.md);
see [NOTICE](NOTICE).
