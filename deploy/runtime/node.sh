#!/usr/bin/env bash
# Node.js 18, 20, 22, 24 from nodejs.org, each checked against the release's SHASUMS256.
set -euo pipefail
for major in 18 20 22 24; do
  base=https://nodejs.org/dist/latest-v$major.x
  sums=$(curl -fsSL "$base/SHASUMS256.txt")
  file=$(echo "$sums" | awk '/linux-x64.tar.xz$/ {print $2}')
  curl -fsSL -o "/tmp/$file" "$base/$file"
  echo "$sums" | grep " $file\$" | (cd /tmp && sha256sum -c -)
  mkdir -p "/opt/node/$major"
  tar -xJf "/tmp/$file" -C "/opt/node/$major" --strip-components=1
  rm -f "/tmp/$file"
  # yarn and pnpm in the image itself (corepack would fetch them at first use)
  PATH="/opt/node/$major/bin:$PATH" npm install -g --no-fund --no-audit yarn pnpm@9
done
