#!/usr/bin/env bash
# The panel's pages in Chromium against a disposable node (Rocky Linux 9: anvisd as
# "anvis", anvis-agent as root). Needs docker, .bin/anvisd and the static agent.
set -euo pipefail
cd "$(dirname "$0")/../.."
PLAYWRIGHT=${PLAYWRIGHT:-1.66.0}
ROCKY=${ROCKY_IMAGE:-mirror.gcr.io/library/rockylinux:9}
AGENT_BIN=${AGENT_BIN:-$PWD/agent/target/x86_64-unknown-linux-musl/release/anvis-agent}
NET=anvis-ui-$$ NODE=anvis-ui-node-$$
PW=$(head -c 24 /dev/urandom | base64 | tr -d '/+=')
cleanup() { docker rm -f "$NODE" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; }
trap cleanup EXIT
docker network create "$NET" >/dev/null
docker run -d --name "$NODE" --network "$NET" --network-alias anvis -e STAFF_PW="$PW" \
  -v "$AGENT_BIN:/usr/sbin/anvis-agent:ro" \
  -v "$PWD/.bin/anvisd:/usr/sbin/anvisd:ro" -v "$PWD/deploy/e2e/node.sh:/node.sh:ro" "$ROCKY" bash /node.sh >/dev/null
# ready, or stopped: a node that stopped while setting up says why (its log), not only that it is gone
for _ in $(seq 600); do
  docker exec "$NODE" test -f /ready 2>/dev/null && break
  [ "$(docker inspect -f '{{.State.Running}}' "$NODE" 2>/dev/null)" = true ] || break
  sleep 1
done
docker exec "$NODE" test -f /ready 2>/dev/null || { echo "the node did not get ready:"; docker logs --tail 40 "$NODE" 2>&1; exit 1; }
status=0
shots=${SHOTS:-}
docker run --rm --network "$NET" -e STAFF_PW="$PW" -v "$PWD/deploy/e2e/ui.mjs:/e2e/ui.mjs:ro" \
  ${shots:+-v "$shots:/shots" -e SHOTS=/shots} \
  "mcr.microsoft.com/playwright:v$PLAYWRIGHT-noble" sh -c "
    mkdir -p /tmp/t && cd /tmp/t && npm init -y >/dev/null && npm i -s playwright@$PLAYWRIGHT >/dev/null 2>&1 &&
    cp /e2e/ui.mjs . && node ui.mjs" || status=$?
errors=$(docker exec "$NODE" grep -c '"level":"ERROR"' /var/log/anvisd.log || true)
echo "anvisd errors: $errors"
if [ "$status" -ne 0 ] || [ "$errors" != "0" ]; then
  docker exec "$NODE" grep '"level":"ERROR"' /var/log/anvisd.log | head -5 || true
  echo "-- the end of anvisd's log"; docker exec "$NODE" tail -n 40 /var/log/anvisd.log || true
  exit 1
fi
echo "ui-it: all passed"
