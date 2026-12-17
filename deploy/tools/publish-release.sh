#!/usr/bin/env bash
# Publishes a built and signed release directory as the GitHub release of a tag (CI, with
# GH_TOKEN and GITHUB_REPOSITORY set). Versions with a suffix (1.0.0-rc.1) and 0.x are
# marked as pre-releases.
#
#   deploy/tools/publish-release.sh <tag> <dir>
set -euo pipefail
tag=${1:?tag} dir=${2:?directory}
api=https://api.github.com/repos/$GITHUB_REPOSITORY
auth=(-H "Authorization: Bearer $GH_TOKEN" -H "Accept: application/vnd.github+json" -H "X-GitHub-Api-Version: 2022-11-28")
ver=${tag#v}
pre=false; [[ $ver == *-* || $ver == 0.* ]] && pre=true
body="Signed release. \`anvisctl update\` checks SHA256SUMS.sig with the key built into it (internal/release) before it trusts any file; by hand: \`anvisctl release-verify <directory with these files>\`."
resp=$(curl -fsS "${auth[@]}" -X POST "$api/releases" \
  -d "$(python3 -c 'import json,sys; print(json.dumps({"tag_name": sys.argv[1], "name": "AnvisPanel " + sys.argv[2], "body": sys.argv[3], "prerelease": sys.argv[4] == "true"}))' "$tag" "$ver" "$body" "$pre")")
id=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' <<< "$resp")
for f in "$dir"/*; do
  curl -fsS "${auth[@]}" -H "Content-Type: application/octet-stream" --data-binary "@$f" \
    "https://uploads.github.com/repos/$GITHUB_REPOSITORY/releases/$id/assets?name=$(basename "$f")" > /dev/null
  echo "uploaded $(basename "$f")"
done
echo "published $tag"
