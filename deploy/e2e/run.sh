#!/usr/bin/env bash
# End-to-end test: Go anvisd + Rust anvis-agent in a Rocky Linux 9 container, driven by the
# hosting service's real client. Needs docker, .bin/anvisd and the static agent (make e2e).
set -euo pipefail
cd "$(dirname "$0")/../.."
CLIENT_IMAGE=${CLIENT_IMAGE:-ghcr.io/shamshodbekdev/xosting-hosting-service:latest}
NET=anvis-e2e-$$ NODE=anvis-e2e-node-$$
PW=$(head -c 24 /dev/urandom | base64 | tr -d '/+=')
cleanup() { docker rm -f "$NODE" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; }
trap cleanup EXIT
docker network create "$NET" >/dev/null
docker run -d --name "$NODE" --network "$NET" --network-alias anvis -e STAFF_PW="$PW" \
  -v "$PWD/agent/target/x86_64-unknown-linux-musl/release/anvis-agent:/usr/sbin/anvis-agent:ro" \
  -v "$PWD/.bin/anvisd:/usr/sbin/anvisd:ro" -v "$PWD/deploy/e2e/node.sh:/node.sh:ro" rockylinux:9 bash /node.sh >/dev/null
for _ in $(seq 180); do docker exec "$NODE" test -f /ready 2>/dev/null && break; sleep 1; done
docker run --rm --network "$NET" --entrypoint python -e STAFF_PW="$PW" \
  -v "$PWD/deploy/e2e/hosting_service_client.py:/e2e.py:ro" "$CLIENT_IMAGE" -c 'exec(open("/e2e.py").read())'
echo "anvisd errors: $(docker exec "$NODE" grep -c '"level":"ERROR"' /var/log/anvisd.log || true)"
