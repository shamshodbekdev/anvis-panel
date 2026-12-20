#!/usr/bin/env bash
# anvis-firewall in a privileged throw-away container: its rules live in that container's own
# network namespace, never the host's. Needs docker.
set -euo pipefail
cd "$(dirname "$0")"
ROCKY=${ROCKY_IMAGE:-mirror.gcr.io/library/rockylinux:9}
docker run --rm --privileged -v "$PWD/anvis-firewall:/usr/sbin/anvis-firewall:ro" -v "$PWD/firewall_checks.sh:/checks.sh:ro" \
  "$ROCKY" sh -c 'dnf -q -y install iptables-nft iproute python3 procps-ng >/dev/null 2>&1 && bash /checks.sh'
echo "firewall-it: all passed"
