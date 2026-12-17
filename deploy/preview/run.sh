#!/usr/bin/env bash
# The public preview of AnvisPanel: an isolated node (Rocky Linux 9: anvis-agent, nginx,
# Apache, anvisd) next to Pebble, Let's Encrypt's test CA. The panel is published on the
# host's loopback only (PREVIEW_PORT); the host's nginx puts it on the web.
#
#   deploy/preview/run.sh          build, then start (first start makes the accounts)
#   deploy/preview/run.sh update   rebuild and restart with the same data
#   deploy/preview/run.sh destroy  remove containers, network and data
set -euo pipefail
cd "$(dirname "$0")/../.."
PORT=${PREVIEW_PORT:-16010} NET=anvis-preview NODE=anvis-preview-node CA=anvis-preview-pebble
BIN=/opt/anvis-preview/bin CREDS=/root/anvis-preview-credentials

if [ "${1:-}" = destroy ]; then
  docker rm -f "$NODE" "$CA" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
  exit 0
fi

make -s agent-build >/dev/null
docker run --rm -v "$PWD":/src -w /src -e CGO_ENABLED=0 mirror.gcr.io/library/golang:1.27 \
  go build -trimpath -ldflags "-s -w -X main.version=$(git rev-parse --short HEAD)" -o .bin/anvisd ./cmd/anvisd
install -d -m 755 "$BIN"
install -m 755 .bin/anvisd agent/target/x86_64-unknown-linux-musl/release/anvis-agent "$BIN/"

docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
if ! docker inspect "$CA" >/dev/null 2>&1; then
  # always valid: the preview's sites are not on the internet, so nothing could validate them
  docker run -d --name "$CA" --network "$NET" --network-alias pebble --restart unless-stopped \
    -e PEBBLE_VA_ALWAYS_VALID=1 -e PEBBLE_VA_NOSLEEP=1 ghcr.io/letsencrypt/pebble:latest >/dev/null
fi
if docker inspect "$NODE" >/dev/null 2>&1; then
  docker restart "$NODE" >/dev/null   # new binaries, same data
else
  umask 077
  ADMIN_PW=$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | cut -c1-16)
  DEMO_PW=$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | cut -c1-16)
  printf 'admin %s\ndemo %s\n' "$ADMIN_PW" "$DEMO_PW" > "$CREDS"
  docker run -d --name "$NODE" --network "$NET" --restart unless-stopped --hostname anvis-preview \
    -p "127.0.0.1:$PORT:1600" -e ADMIN_PW="$ADMIN_PW" -e DEMO_PW="$DEMO_PW" \
    -v "$BIN:/opt/anvis/bin:ro" -v "$PWD/deploy/preview/node.sh:/node.sh:ro" \
    mirror.gcr.io/library/rockylinux:9 bash /node.sh >/dev/null
fi
for _ in $(seq 600); do docker exec "$NODE" test -f /var/lib/anvis/.ready 2>/dev/null && break; sleep 1; done
for _ in $(seq 1200); do curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1 && break; sleep 0.5; done
curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null && echo "preview up on 127.0.0.1:$PORT (accounts in $CREDS)"
