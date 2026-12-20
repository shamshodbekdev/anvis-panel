#!/usr/bin/env bash
# The runtime image as an account gets it: its UID, no capabilities, a read-only root, the
# plan's limits, its home the only writable place. Every language runs; nothing reaches past
# the container. Needs docker. RUNTIME_IMAGE to test a built image (default: build it).
set -euo pipefail
cd "$(dirname "$0")"
IMAGE=${RUNTIME_IMAGE:-anvis-runtime:it}
[ -n "${RUNTIME_IMAGE:-}" ] || docker build -q -t "$IMAGE" . >/dev/null
NAME=anvis-runtime-it-$$
HOME_DIR=$(mktemp -d)
cleanup() {
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  # files the container made belong to its UID: remove them through a container
  docker run --rm -v "$HOME_DIR:/h" "$IMAGE" sh -c 'rm -rf /h/* /h/.[!.]*' >/dev/null 2>&1 || true
  rmdir "$HOME_DIR" 2>/dev/null || true
}
trap cleanup EXIT
chmod 777 "$HOME_DIR"
docker run -d --name "$NAME" --user 4242:4242 --read-only --tmpfs /tmp:size=256m,mode=1777,exec \
  --cap-drop ALL --security-opt no-new-privileges --pids-limit 200 --memory 512m --memory-swap 512m --cpus 1 \
  --network none -e HOME=/var/www/u1 -w /var/www/u1 -v "$HOME_DIR:/var/www/u1" "$IMAGE" sleep infinity >/dev/null
docker cp fcgi_probe.py "$NAME:/tmp/fcgi_probe.py" 2>/dev/null || docker exec -i "$NAME" sh -c 'cat > /tmp/fcgi_probe.py' < fcgi_probe.py
docker cp runtime_checks.sh "$NAME:/tmp/checks.sh" 2>/dev/null || docker exec -i "$NAME" sh -c 'cat > /tmp/checks.sh' < runtime_checks.sh
docker exec "$NAME" bash /tmp/checks.sh
# beyond its memory: the kernel stops the program, inside the container only
set +e
docker exec "$NAME" python3.12 -c 'b = bytearray(700 * 1024 * 1024); b[::4096] = b"x" * len(b[::4096])'
rc=$?
set -e
if [ "$rc" -eq 137 ]; then echo "PASS memory limit: a 700 MB program is stopped"; else echo "FAIL memory limit (exit $rc)"; exit 1; fi
[ "$(docker inspect -f '{{.State.Running}}' "$NAME")" = true ] && echo "PASS the container lives on"
docker rm -f "$NAME" >/dev/null

# anvis-init: what the panel asks for keeps running
docker run --rm -v "$HOME_DIR:/h" "$IMAGE" sh -c 'rm -rf /h/* /h/.[!.]*' >/dev/null
CFG=$(mktemp -d)
chmod 755 "$CFG"
cp apps-it.json "$CFG/apps.json"
chmod 644 "$CFG/apps.json"
docker run -d --name "$NAME" --user 4242:4242 --read-only --tmpfs /tmp:size=256m,mode=1777,exec \
  --cap-drop ALL --security-opt no-new-privileges --pids-limit 200 --memory 512m --memory-swap 512m --cpus 1 \
  --network none -e HOME=/var/www/u1 -w /var/www/u1 -v "$HOME_DIR:/var/www/u1" -v "$CFG:/etc/anvis/account:ro" "$IMAGE" >/dev/null
docker exec -i "$NAME" sh -c 'cat > /tmp/fcgi_probe.py' < fcgi_probe.py
docker exec -i "$NAME" sh -c 'cat > /tmp/init_checks.sh' < init_checks.sh
docker exec "$NAME" bash /tmp/init_checks.sh
docker stop -t 15 "$NAME" >/dev/null
if [ "$(docker inspect -f '{{.State.ExitCode}}' "$NAME")" = 0 ]; then echo "PASS stops cleanly"; else echo "FAIL stop"; docker logs "$NAME" | tail; exit 1; fi
rm -rf "$CFG"
echo "runtime-it: all passed"
