#!/usr/bin/env bash
# deploy/install.sh on a fresh Rocky Linux 9 container (systemd stood in by
# deploy/tools/fake_systemctl.py): a release built and signed with a throw-away key. Checks
# (deploy/tools/install_it.py): it refuses another panel and a release its key did not sign;
# installs the stack and the panel, which answers on port 1500, signs the administrator in and
# makes an account through the agent; a second run changes nothing.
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
docker run --rm -v "$work":/work:ro -v "$PWD/deploy":/deploy:ro "$ROCKY" sh -c '
  dnf -q -y install python3 procps-ng util-linux >/dev/null 2>&1 && python3 /deploy/tools/install_it.py'
