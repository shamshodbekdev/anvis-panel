# AnvisPanel — notes for contributors and coding agents

## Layout
- `cmd/anvisd` — the unprivileged control plane (Go). `internal/compat/ispmgr` is the
  ISPmanager-6-compatible wire layer; `internal/ispfuncs` implements its functions;
  `internal/store` is SQLite (migrations in `internal/store/schema`, never edit an applied one —
  add the next number).
- `agent/` — `anvis-agent`, the root agent (Rust). A closed list of typed operations
  (`agent/src/ops.rs` dispatch); every name and path is checked again on the agent side.
- `docs/ROADMAP.md` is the plan; `docs/ISPMGR-COMPAT.md` is the contract with the clients:
  update it with every function added.

## Rules
- Code is written from scratch. Never copy another panel's code, CSS, icons or images.
- No IP addresses, customer names or customer counts in the repository.
- Small commits: one logical unit with its tests. Pushed history is never rewritten.
  Commits are dated in the maintainer's time zone: `TZ=Asia/Tashkent git commit …`.
- The node is changed first, the store follows: a refused write leaves both as they were.
- Only password hashes reach the agent, never passwords.
- Page text is written in Uzbek; every new string gets its Russian and English line in
  `internal/ui/static/js/i18n/{ru,en}.js` (`TestDictionariesCoverThePages` fails otherwise).
  Text set outside `h()` (`textContent`, `document.title`) goes through `t()`.
- Releases come only from CI (`vX.Y.Z` tag → `.github/workflows/release.yml`), signed with the
  release key held as the `ANVIS_RELEASE_KEY` secret. Its private half is never committed,
  printed or put in a test; tests sign with throw-away keys (`deploy/tools/update-it.sh`).
- The shadow run (`deploy/shadow/`) pins the hosting service's image (by image id; it exists
  only where it runs live, so ci-local requires it and GitHub's runners use
  `order_direct.py`) and the mobile panel's commit: move them deliberately, to what runs live.

## Before every push: the whole CI, locally
```
deploy/tools/ci-local.sh          # every job of .github/workflows/ci.yml on a copy of HEAD
deploy/tools/ci-local.sh go|agent # one job
```
It tests what is committed (not the working copy), runs the unit tests as an ordinary user
(like CI) and the integration tests against real servers in Rocky Linux 9 containers.
Push only when it ends with `ci-local: all passed`; then watch the GitHub run until it is green.

Tests must not depend on chance (random ids that may collide), on running as root, or on timing.
Container images come from `mirror.gcr.io/library/…` (Docker Hub rate-limits shared runners).

## Quick checks while working
```
# Go (no host toolchain needed)
docker run --rm -v "$PWD":/src -v anvis-gomod:/go/pkg/mod -w /src -e GOCACHE=/tmp/gocache \
  mirror.gcr.io/library/golang:1.27 sh -c 'gofmt -l . ; go vet ./... && go test -race ./...'
# Rust agent (from agent/; image anvis-rust = rust + rustfmt, clippy, musl)
docker run --rm -v "$PWD":/src -w /src -v anvis-cargo:/usr/local/cargo/registry anvis-rust \
  sh -c 'cargo fmt && cargo clippy --all-targets -- -D warnings && cargo test'
make runtime-it firewall-it container-it agent-it agent-web-it agent-mail-it agent-dns-it agent-cron-it agent-files-it agent-pg-it agent-render-check acme-it qr-it ui-it e2e
```
Never run the integration scripts (`agent/tests/*.py`) on a live server: they create and delete
accounts. ACME is tested against Pebble only.
