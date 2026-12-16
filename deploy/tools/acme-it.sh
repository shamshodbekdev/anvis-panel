#!/usr/bin/env bash
# ACME client against Pebble (Let's Encrypt's test CA) with real HTTP-01 validation:
# Pebble resolves the test name through Docker's DNS and fetches every challenge from
# the test process. Needs docker; nothing touches Let's Encrypt.
set -euo pipefail
cd "$(dirname "$0")/../.."
NET=anvis-acme-$$ CA=anvis-pebble-$$ HOST=site.anvis-it.test
cleanup() { docker rm -f "$CA" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; }
trap cleanup EXIT
docker network create "$NET" >/dev/null
docker run -d --name "$CA" --network "$NET" --network-alias pebble -e PEBBLE_VA_NOSLEEP=1 \
  ghcr.io/letsencrypt/pebble:latest >/dev/null
docker run --rm --network "$NET" --network-alias "$HOST" --network-alias "www.$HOST" \
  -v "$PWD":/src -w /src -e GOCACHE=/tmp/gocache -e GOFLAGS=-buildvcs=false \
  -e ANVIS_PEBBLE=https://pebble:14000/dir -e ANVIS_PEBBLE_HOST="$HOST" "${GO_IMAGE:-golang:1.27}" \
  go test -count=1 -v -run TestPebble ./internal/acme
