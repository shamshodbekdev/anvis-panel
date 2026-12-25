#!/usr/bin/env bash
# Shadow run: the platform's own clients against a disposable AnvisPanel node, as they will
# run after the cut-over.
#
#   - the hosting service: the image that runs live (pinned by its image id), its panel client
#     (deploy/e2e/hosting_service_client.py) and its own provisioning, certificate and lifecycle
#     code (deploy/shadow/platform.py). That build exists on the platform's server, not in a
#     public registry: where it cannot be had (GitHub's runners) these steps are left out and
#     the order is made with the same panel calls (deploy/shadow/order_direct.py);
#     SHADOW_REQUIRE_PLATFORM=1 (ci-local) makes a missing image a failure instead
#   - the mobile panel: built from its public source at the commit that runs live, with its
#     file agent, on the node; its API driven through every section (deploy/shadow/mobile.py)
#
# Certificates come from Pebble, Let's Encrypt's test CA, on the test network; site names
# resolve to the node there. Needs docker, .bin/anvisd and the static agent (make shadow).
#
#   MOBILE_SRC=<checkout>  use a local mobile panel checkout instead of the pinned commit
set -euo pipefail
cd "$(dirname "$0")/../.."
ROCKY=${ROCKY_IMAGE:-mirror.gcr.io/library/rockylinux:9}
GO_IMAGE=${GO_IMAGE:-mirror.gcr.io/library/golang:1.27}
AGENT_BIN=${AGENT_BIN:-$PWD/agent/target/x86_64-unknown-linux-musl/release/anvis-agent}
HOSTING_IMAGE=${HOSTING_IMAGE:-ghcr.io/shamshodbekdev/xosting-hosting-service@sha256:a1c16620d5d10dc4078ae05ad0345ae3d01980bb1ab9755ef2e93a553e7eb958}
MOBILE_REPO=https://github.com/shamshodbekdev/mobil-panel.git
MOBILE_REF=${MOBILE_REF:-b74a040712e2d156a4615dbdc0e66f89940644eb}

NET=anvis-shadow-$$ NODE=anvis-shadow-node-$$ CA=anvis-shadow-pebble-$$ VOL=anvis-shadow-$$
WORK=$(mktemp -d)
secret() { head -c 48 /dev/urandom | base64 | tr -d '/+=' | head -c 40; }
PW=$(secret) JWT=$(secret) FSKEY=$(secret)
USER_ID=$(python3 -c 'import uuid; print(uuid.uuid4())')
cleanup() {
  docker rm -f "$NODE" "$CA" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
  docker volume rm "$VOL" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

echo "== the mobile panel at ${MOBILE_SRC:-$MOBILE_REF}"
if [ -n "${MOBILE_SRC:-}" ]; then
  src=$(readlink -f "$MOBILE_SRC")
else
  src=$WORK/mobile
  git init -q "$src" && git -C "$src" fetch -q --depth 1 "$MOBILE_REPO" "$MOBILE_REF" && git -C "$src" checkout -q FETCH_HEAD
fi
mkdir -p "$WORK/bin"
docker run --rm -v "$src":/src:ro -v "$WORK/bin":/out -v anvis-gomod:/go/pkg/mod -w /src -e CGO_ENABLED=0 \
  -e GOCACHE=/tmp/gocache -e GOFLAGS=-buildvcs=false "$GO_IMAGE" \
  sh -c 'go build -trimpath -o /out/panel ./cmd/panel && go build -trimpath -o /out/fsagent ./cmd/fsagent && chmod 755 /out/*'

docker network create "$NET" >/dev/null
docker volume create "$VOL" >/dev/null
docker run -d --name "$CA" --network "$NET" --network-alias pebble -e PEBBLE_VA_NOSLEEP=1 \
  -v "$PWD/deploy/e2e/pebble-config.json:/pebble.json:ro" ghcr.io/letsencrypt/pebble:latest -config /pebble.json >/dev/null
aliases=()
for n in e2e-site.uz xs9001.e2e-host.uz shadow-mobile.uz; do aliases+=(--network-alias "$n" --network-alias "www.$n"); done
docker run -d --name "$NODE" --network "$NET" --network-alias anvis "${aliases[@]}" \
  -e STAFF_PW="$PW" -e JWT_SECRET="$JWT" -e FSAGENT_KEY="$FSKEY" -e SITE_IP=auto \
  -v "$AGENT_BIN:/usr/sbin/anvis-agent:ro" -v "$PWD/.bin/anvisd:/usr/sbin/anvisd:ro" \
  -v "$PWD/deploy/e2e/node.sh:/node.sh:ro" -v "$PWD/deploy/shadow/node-extra.sh:/node-extra.sh:ro" \
  -v "$PWD/deploy/shadow:/shadow:ro" -v "$WORK/bin:/mobile:ro" -v "$VOL:/run/shadow" "$ROCKY" bash /node.sh >/dev/null
# ready, or stopped: a node that stopped while setting up says why (its log), not only that it is gone
for _ in $(seq 600); do
  docker exec "$NODE" test -f /ready 2>/dev/null && break
  [ "$(docker inspect -f '{{.State.Running}}' "$NODE" 2>/dev/null)" = true ] || break
  sleep 1
done
docker exec "$NODE" test -f /ready 2>/dev/null || { echo "the node did not get ready:"; docker logs --tail 40 "$NODE" 2>&1; exit 1; }

status=0
platform() {
  docker run --rm --network "$NET" --entrypoint python -e STAFF_PW="$PW" -e JWT_SECRET="$JWT" \
    -e SHADOW_USER="$USER_ID" -v "$VOL:/run/shadow" -v "$PWD/deploy/shadow/platform.py:/shadow.py:ro" \
    -v "$PWD/deploy/e2e/hosting_service_client.py:/client.py:ro" "$HOSTING_IMAGE" "$@" || status=1
}
if docker image inspect "$HOSTING_IMAGE" >/dev/null 2>&1 || docker pull -q "$HOSTING_IMAGE" >/dev/null 2>&1; then
  have_platform=1
elif [ "${SHADOW_REQUIRE_PLATFORM:-}" = 1 ]; then
  echo "shadow-it: the hosting service's image $HOSTING_IMAGE is not here"; exit 1
else
  have_platform=0
  echo "== the hosting service's image is not available here: its steps run in ci-local"
fi
if [ "$have_platform" = 1 ]; then
  echo "== hosting service: its panel client"
  platform -c 'exec(open("/client.py").read())'
  echo "== hosting service: a hosting order"
  platform -c 'import sys; sys.argv[1:] = ["order"]; exec(open("/shadow.py").read())'
else
  echo "== a hosting order, with the hosting service's panel calls"
  docker exec -e STAFF_PW="$PW" -e SHADOW_USER="$USER_ID" "$NODE" python3 -I /shadow/order_direct.py || status=1
fi
echo "== mobile panel"
docker exec -e JWT_SECRET="$JWT" "$NODE" python3 /shadow/mobile.py || status=1
if [ "$have_platform" = 1 ]; then
  echo "== hosting service: a reseller order"
  platform -c 'import sys; sys.argv[1:] = ["reseller"]; exec(open("/shadow.py").read())'
  echo "== hosting service: the hosting order ends"
  platform -c 'import sys; sys.argv[1:] = ["terminate"]; exec(open("/shadow.py").read())'
fi

for log in anvisd mobile-panel fsagent; do
  n=$(docker exec "$NODE" grep -c '"level":"ERROR"' "/var/log/$log.log" || true)
  echo "$log errors: $n"
  [ "$n" = 0 ] || { docker exec "$NODE" grep '"level":"ERROR"' "/var/log/$log.log" | head -5; status=1; }
done
[ "$status" -eq 0 ] || { echo "shadow-it: FAILED"; exit 1; }
echo "shadow-it: all passed"
