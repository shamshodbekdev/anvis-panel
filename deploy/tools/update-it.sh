#!/usr/bin/env bash
# anvisctl update / backup / restore on a real installation in a Rocky Linux 9 container:
# three releases are built and signed with a throw-away key (an old one installed first, a
# newer one, one whose panel does not start) plus a copy whose checksum list was changed after
# signing, and served over HTTP inside the container. Checks (deploy/tools/update_it.py):
# the update installs, keeps the data and makes a backup; the changed copy is refused; the
# release that does not start is rolled back; a backup restores.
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
# a throw-away release key: only this run trusts it
seed=$(head -c 32 /dev/urandom | base64)
docker run --rm -v "$PWD":/src -v "$work":/out -v "$AGENT_BIN":/agent:ro -v anvis-gomod:/go/pkg/mod -w /src \
  -e GOCACHE=/tmp/gocache -e GOFLAGS=-buildvcs=false -e ANVIS_RELEASE_KEY="$seed" "$GO_IMAGE" sh -c '
  set -e
  for v in 0.0.1 0.0.2 0.0.3; do deploy/tools/release.sh $v /out/$v /agent >/dev/null; done
  # 0.0.3: its anvisd tells its version but does not start
  mkdir /tmp/b && tar -xzf /out/0.0.3/anvis-0.0.3-linux-amd64.tar.gz -C /tmp/b
  printf "#!/bin/sh\n[ \"\$1\" = -version ] && { echo anvisd 0.0.3; exit 0; }\necho broken >&2; exit 1\n" > /tmp/b/anvisd
  chmod 755 /tmp/b/anvisd
  tar --sort=name --owner=0 --group=0 --numeric-owner -C /tmp/b -czf /out/0.0.3/anvis-0.0.3-linux-amd64.tar.gz anvis-agent anvisctl anvisd
  (cd /out/0.0.3 && sha256sum anvis-0.0.3-linux-amd64.tar.gz > SHA256SUMS)
  tar -xzf /out/0.0.1/anvis-0.0.1-linux-amd64.tar.gz -C /tmp anvisctl
  /tmp/anvisctl release-sign /out/0.0.3
  /tmp/anvisctl release-key > /out/pubkey
  # 0.0.2 again, its signed list then changed on the way (another version named in it)
  cp -r /out/0.0.2 /out/tampered
  sed -i "s/0\.0\.2/0.0.9/" /out/tampered/SHA256SUMS && mv /out/tampered/anvis-0.0.2-linux-amd64.tar.gz /out/tampered/anvis-0.0.9-linux-amd64.tar.gz'
docker run --rm -v "$work":/rel:ro -v "$PWD/deploy/tools/update_it.py":/update_it.py:ro "$ROCKY" sh -c '
  dnf -q -y install python3 procps-ng util-linux >/dev/null 2>&1 && python3 /update_it.py'
