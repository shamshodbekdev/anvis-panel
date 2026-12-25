#!/usr/bin/env bash
# Every step of .github/workflows/ci.yml, run here before a push, so that a push only goes
# out when CI will pass. Needs docker. Images come from mirror.gcr.io like in CI.
#   deploy/tools/ci-local.sh          all jobs
#   deploy/tools/ci-local.sh go       only the Go job
#   deploy/tools/ci-local.sh agent    only the Rust agent job
set -euo pipefail
cd "$(dirname "$0")/../.."
# Test what is committed, as CI does: a copy of HEAD, without uncommitted changes.
if [ -z "${CI_LOCAL_TREE:-}" ]; then
  tree=$(mktemp -d /tmp/anvis-ci-XXXXXX)
  chmod 755 "$tree" # the tests run as an ordinary user
  trap 'rm -rf "$tree"' EXIT
  git archive HEAD | tar -x -C "$tree"
  # the archive dates files to the commit: newer dates make cargo rebuild the agent
  # instead of taking a binary built earlier from other sources
  find "$tree" -type f -exec touch {} +
  printf '== testing %s\n' "$(git log -1 --format='%h %s')"
  (cd "$tree" && CI_LOCAL_TREE=1 deploy/tools/ci-local.sh "$@")
  exit
fi
# the agent's build cache outlives the copy
TARGET=${CI_LOCAL_TARGET:-/var/cache/anvis-ci/target}
mkdir -p "$TARGET"
GO_IMAGE=${GO_IMAGE:-mirror.gcr.io/library/golang:1.27}
ROCKY=${ROCKY_IMAGE:-mirror.gcr.io/library/rockylinux:9}
RUST_IMAGE=${RUST_IMAGE:-anvis-rust}
export GO_IMAGE
what=${1:-all}

step() { printf '\n== %s\n' "$*"; }

# dnf inside the test containers: a mirror that fails once is tried again quietly; the
# last try is shown, so a step never stops without saying why
INST='inst() { for i in 1 2; do dnf -q -y "$@" >/dev/null 2>&1 && return 0; sleep 5; done; dnf -y "$@"; }; '

go_job() {
  step "go: gofmt, vet, test -race, build"
  docker run --rm -v "$PWD":/src -v anvis-gomod:/go/pkg/mod -w /src -e GOCACHE=/tmp/gocache \
    -e GOFLAGS=-buildvcs=false "$GO_IMAGE" sh -ec '
      test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
      go mod download
      # CI runs vet and the tests as an ordinary user: so do they here
      mkdir -p /tmp/gocache && chown 65534:65534 /tmp/gocache
      setpriv --reuid=65534 --regid=65534 --clear-groups -- env HOME=/tmp go vet ./...
      setpriv --reuid=65534 --regid=65534 --clear-groups -- env HOME=/tmp go test -race -count=1 ./...
      CGO_ENABLED=0 go build -trimpath -o /tmp/anvisd ./cmd/anvisd'
  step "go: ACME client against Pebble"
  deploy/tools/acme-it.sh
  step "go: QR codes scan"
  deploy/tools/qr-it.sh
}

agent_job() {
  # CI installs the newest stable toolchain: keep the local image on it, or new clippy
  # lints would only show up in CI.
  step "agent: update the stable toolchain"
  local c=anvis-rust-up-$$
  docker run --name "$c" "$RUST_IMAGE" sh -c "$INST"'rustup update stable --no-self-update >/dev/null && rustc --version'
  docker commit "$c" "$RUST_IMAGE" >/dev/null
  docker rm "$c" >/dev/null
  step "agent: fmt, clippy, test, static build"
  docker run --rm -v "$PWD/agent":/src -v "$TARGET":/src/target -w /src -v anvis-cargo:/usr/local/cargo/registry "$RUST_IMAGE" sh -ec '
    cargo fmt --check
    cargo clippy --all-targets -- -D warnings
    # CI runs the unit tests as an ordinary user: so do they here
    exe=$(cargo test --no-run 2>&1 | sed -n "s/.*Executable unittests src\/main.rs (\(.*\))/\1/p")
    test -n "$exe"
    setpriv --reuid=65534 --regid=65534 --clear-groups -- "$exe" -q
    cargo build -q --release --target x86_64-unknown-linux-musl'
  local bin="$TARGET/x86_64-unknown-linux-musl/release/anvis-agent"
  step "agent: integration"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/integration.py":/it.py:ro "$ROCKY" sh -c "$INST"'
    inst install python3 procps-ng util-linux; groupadd -r anvisweb; useradd -r apache
    mkdir -p /run/anvis /var/www; (/usr/sbin/anvis-agent --max-in-flight 64 2>/tmp/agent.log &); sleep 0.5; python3 /it.py'
  step "agent: nginx -t / httpd -t"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/render_check.py":/rc.py:ro "$ROCKY" sh -c "$INST"'
    inst install python3 nginx httpd openssl && python3 /rc.py'
  step "agent: web operations"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/web_it.py":/wit.py:ro "$ROCKY" sh -c "$INST"'
    inst install python3 nginx httpd openssl procps-ng util-linux logrotate && python3 /wit.py'
  step "agent: mail, FTP and MySQL"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/mail_it.py":/mit.py:ro -v "$PWD/deploy/cutover/anvis-cutover":/anvis-cutover:ro "$ROCKY" sh -c "$INST"'
    inst install epel-release dnf-plugins-core && dnf config-manager --set-enabled crb &&
    inst install --allowerasing python3 procps-ng util-linux openssl curl mysql-server dovecot exim proftpd libcap &&
    setcap -r /usr/libexec/mysqld && python3 /mit.py'
  step "agent: DNS"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/dns_it.py":/dit.py:ro "$ROCKY" sh -c "$INST"'
    inst install epel-release && inst install python3 procps-ng mysql-server pdns bind-utils libcap &&
    inst --setopt=tsflags= install pdns-backend-mysql && setcap -r /usr/libexec/mysqld && python3 /dit.py'
  step "agent: cron"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/cron_it.py":/cit.py:ro "$ROCKY" sh -c "$INST"'
    inst install python3 cronie procps-ng util-linux && python3 /cit.py'
  step "agent: file manager"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/files_it.py":/fit.py:ro "$ROCKY" sh -c "$INST"'
    inst install python3 zip unzip tar procps-ng util-linux && python3 /fit.py'
  step "agent: PostgreSQL"
  docker run --rm -v "$bin":/usr/sbin/anvis-agent:ro -v "$PWD/agent/tests/pg_it.py":/pit.py:ro "$ROCKY" sh -c "$INST"'
    inst install python3 postgresql-server postgresql procps-ng util-linux && python3 /pit.py'
  step "agent: panel pages in Chromium"
  docker run --rm -v "$PWD":/src -v anvis-gomod:/go/pkg/mod -w /src -e CGO_ENABLED=0 -e GOCACHE=/tmp/gocache \
    -e GOFLAGS=-buildvcs=false "$GO_IMAGE" go build -trimpath -o .bin/anvisd ./cmd/anvisd
  AGENT_BIN="$bin" deploy/e2e/ui-it.sh
  step "agent: shadow run (hosting service, mobile panel)"
  SHADOW_REQUIRE_PLATFORM=1 AGENT_BIN="$bin" deploy/shadow/shadow-it.sh
  step "agent: anvisctl update, backup and restore"
  AGENT_BIN="$bin" deploy/tools/update-it.sh
  step "agent: accounts' containers on a real Docker"
  AGENT_BIN="$bin" agent/tests/container-it.sh
  step "agent: cut-over and rollback"
  docker run --rm -v "$PWD":/s:ro -w /s mirror.gcr.io/koalaman/shellcheck:stable -e SC2015 deploy/cutover/anvis-cutover
  AGENT_BIN="$bin" deploy/cutover/cutover-it.sh
  step "agent: the installer on a fresh Rocky Linux 9"
  docker run --rm -v "$PWD":/s:ro -w /s mirror.gcr.io/koalaman/shellcheck:stable deploy/install.sh deploy/tools/install-it.sh
  AGENT_BIN="$bin" deploy/tools/install-it.sh
}

runtime_job() {
  step "runtime: shellcheck"
  docker run --rm -v "$PWD":/s:ro -w /s mirror.gcr.io/koalaman/shellcheck:stable deploy/runtime/*.sh deploy/runtime/anvis-use deploy/runtime/anvis-python deploy/firewall/anvis-firewall deploy/firewall/*.sh
  step "runtime: build the image, every language as the account, the limits"
  deploy/runtime/runtime-it.sh
  step "runtime: the containers' firewall"
  deploy/firewall/firewall-it.sh
}

# Actions on a Node.js version GitHub is dropping warn on every run: none allowed.
step "workflow: actions on a supported Node.js"
python3 deploy/tools/check-actions.py

case "$what" in
  go) go_job ;;
  agent) agent_job ;;
  runtime) runtime_job ;;
  all) go_job; agent_job; runtime_job ;;
  *) echo "usage: $0 [all|go|agent|runtime]" >&2; exit 2 ;;
esac
printf '\n== ci-local: all passed\n'
