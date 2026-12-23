#!/usr/bin/env bash
# anvis-cutover on a stand-in of a server with the previous panel, in a Rocky Linux 9 container:
# its database (MySQL 8, internal/importer/testdata/ispmgr.sql), its web server on the panel
# port with its own certificate, its cron jobs and nginx include. A release is built and signed
# with a throw-away key. Checks (deploy/cutover/cutover_it.py): install refuses what that key
# did not sign; rehearse leaves nothing behind; a switch that cannot finish rolls itself back;
# switch serves AnvisPanel on the old address with the imported accounts; finish moves the
# traffic log to AnvisPanel's own; rollback restores every file they changed, byte for byte.
#
# Needs docker and the static agent (as the agent job builds it).
set -euo pipefail
cd "$(dirname "$0")/../.."
ROCKY=${ROCKY_IMAGE:-mirror.gcr.io/library/rockylinux:9}
GO_IMAGE=${GO_IMAGE:-mirror.gcr.io/library/golang:1.27}
AGENT_BIN=${AGENT_BIN:-$PWD/agent/target/x86_64-unknown-linux-musl/release/anvis-agent}
work=$(mktemp -d)
# the containers write as root: remove their files the same way (CI runs as an ordinary user)
trap 'docker run --rm -v "$work":/w "$ROCKY" sh -c "rm -rf /w/*" >/dev/null 2>&1; rm -rf "$work"' EXIT
seed=$(head -c 32 /dev/urandom | base64)
docker run --rm -v "$PWD":/src -v "$work":/out -v "$AGENT_BIN":/agent:ro -v anvis-gomod:/go/pkg/mod -w /src \
  -e GOCACHE=/tmp/gocache -e GOFLAGS=-buildvcs=false -e ANVIS_RELEASE_KEY="$seed" "$GO_IMAGE" sh -c '
  set -e
  deploy/tools/release.sh 0.0.1 /out/rel /agent >/dev/null
  tar -xzf /out/rel/anvis-0.0.1-linux-amd64.tar.gz -C /tmp anvisctl
  /tmp/anvisctl release-key > /out/pubkey'
docker run --rm -v "$work":/work:ro -v "$PWD/deploy":/deploy:ro \
  -v "$PWD/internal/importer/testdata/ispmgr.sql":/ispmgr.sql:ro "$ROCKY" sh -c '
  dnf -q -y install python3 mysql-server nginx httpd rpm-build openssl procps-ng util-linux cronie iproute systemd libcap >/dev/null 2>&1 &&
  setcap -r /usr/libexec/mysqld &&
  python3 /deploy/cutover/cutover_it.py'
