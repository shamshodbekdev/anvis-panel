#!/usr/bin/env bash
# The agent makes accounts' containers on a real Docker (the host's, through its socket):
# the agent runs as root in a Rocky Linux 9 container, the accounts' containers run beside
# it. Needs docker and the static agent (AGENT_BIN). Never run on a live server.
set -euo pipefail
cd "$(dirname "$0")/../.."
AGENT_BIN=${AGENT_BIN:-$PWD/agent/target/x86_64-unknown-linux-musl/release/anvis-agent}
ROCKY=${ROCKY_IMAGE:-mirror.gcr.io/library/rockylinux:9}
ID=$$
WORK=$(mktemp -d /tmp/anvis-cit.XXXXXX)
chmod 755 "$WORK"  # the homes below it are reached by their accounts (sshd changes into them)
IMAGE=anvis-runtime-standin:it
NET=anvis-hosting-it-$ID
cleanup() {
  docker ps -aq --filter "name=^anvis-cit${ID}[ab]$" | xargs -r docker rm -f >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
  docker run --rm -v "$WORK:$WORK" "$ROCKY" rm -rf "$WORK/www" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT
# the agent's flags do the isolating, whatever the image: a small one with bash and python
printf 'FROM %s\nRUN dnf -q -y install python3 procps-ng openssh-server rsync >/dev/null && dnf clean all\nCMD ["sleep", "infinity"]\n' "$ROCKY" |
  docker build -q -t "$IMAGE" - >/dev/null
docker run --rm -e IT_ID="$ID" -e WORK="$WORK" -e IMAGE="$IMAGE" -e NET="$NET" \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$(command -v docker):/usr/bin/docker:ro" \
  -v "$WORK:$WORK" -v "$AGENT_BIN:/usr/sbin/anvis-agent:ro" -v "$PWD/agent/tests/container_it.py:/cit.py:ro" -v "$PWD/deploy/ssh/anvis-ssh.conf:/anvis-ssh.conf:ro" \
  "$ROCKY" sh -c 'dnf -q -y install python3 openssh-server openssh-clients openssl rsync >/dev/null 2>&1 && python3 /cit.py'
