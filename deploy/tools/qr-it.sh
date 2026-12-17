#!/usr/bin/env bash
# The QR codes of two-factor sign-in must scan: internal/qr draws a symbol of every
# version it makes, and a real decoder (zbar) must read back exactly what was put in.
set -euo pipefail
cd "$(dirname "$0")/../.."
GO_IMAGE=${GO_IMAGE:-mirror.gcr.io/library/golang:1.27}
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
chmod 777 "$out"
docker run --rm -v "$PWD":/src -v "$out":/out -e QR_PNG_DIR=/out -w /src -e GOCACHE=/tmp/gocache \
  -e GOFLAGS=-buildvcs=false "$GO_IMAGE" go test -count=1 -run TestWriteForDecoder ./internal/qr
docker run --rm -v "$out":/qr:ro mirror.gcr.io/library/debian:stable-slim sh -c '
  apt-get -qq update >/dev/null && apt-get -qq install -y zbar-tools >/dev/null 2>&1
  i=0; fail=0
  while read -r want; do
    i=$((i+1)); f=$(printf "/qr/v%02d.png" $i)
    got=$(zbarimg -q --raw "$f" 2>/dev/null || true)
    if [ "$got" = "$want" ]; then echo "PASS version $i"; else echo "FAIL version $i"; fail=1; fi
  done < /qr/want.txt
  [ "$i" -eq 20 ] || { echo "FAIL: $i symbols"; fail=1; }
  exit $fail'
echo "qr-it: all versions scan"
