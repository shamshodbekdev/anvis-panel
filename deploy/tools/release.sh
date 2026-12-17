#!/usr/bin/env bash
# Builds a release of AnvisPanel into <out>: anvis-<version>-linux-amd64.tar.gz (anvisd,
# anvisctl, anvis-agent) and SHA256SUMS; with ANVIS_RELEASE_KEY set (the release key's seed,
# base64) also SHA256SUMS.sig. Needs go; the agent is built beforehand (static, musl) with
# ANVIS_VERSION=<version>.
#
#   deploy/tools/release.sh <version> <out> <anvis-agent binary>
set -euo pipefail
cd "$(dirname "$0")/../.."
ver=${1:?version} out=${2:?output directory} agent=${3:?agent binary}
[[ $ver =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "version $ver: want X.Y.Z[-suffix]" >&2; exit 2; }
mkdir -p "$out"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
for cmd in anvisd anvisctl; do
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$ver" -o "$tmp/$cmd" "./cmd/$cmd"
done
install -m 755 "$agent" "$tmp/anvis-agent"
[ "$("$tmp/anvisd" -version)" = "anvisd $ver" ] || { echo "anvisd does not say $ver" >&2; exit 1; }
[ "$("$tmp/anvisctl" version)" = "anvisctl $ver" ] || { echo "anvisctl does not say $ver" >&2; exit 1; }
# the same bytes for the same programs: fixed owners, order and times
name=anvis-$ver-linux-amd64.tar.gz
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 -C "$tmp" -cf - anvis-agent anvisctl anvisd | gzip -n > "$out/$name"
(cd "$out" && sha256sum "$name" > SHA256SUMS)
if [ -n "${ANVIS_RELEASE_KEY:-}" ]; then
  "$tmp/anvisctl" release-sign "$out"
  echo "signed with the key $("$tmp/anvisctl" release-key)"
fi
echo "release $ver in $out"
