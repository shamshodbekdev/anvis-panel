#!/usr/bin/env bash
# A disposable AnvisPanel node for the end-to-end test (runs inside a Rocky Linux 9
# container): anvis-agent as root, anvisd as the unprivileged "anvis" user, two presets.
# STAFF_PW comes from the environment. Never run it on a real server.
set -e
dnf -q -y install python3 procps-ng util-linux >/dev/null 2>&1
groupadd -r anvisweb; useradd -r apache; useradd -r -M -s /sbin/nologin anvis
mkdir -p /run/anvis /var/www /var/lib/anvis; chown root:anvis /run/anvis; chmod 750 /run/anvis; chown anvis /var/lib/anvis
/usr/sbin/anvis-agent --allow-uid $(id -u anvis) --socket-gid $(id -g anvis) 2>/var/log/agent.log &
sleep 0.3
echo "$STAFF_PW" | runuser -u anvis -- /usr/sbin/anvisd staff set billing -db /var/lib/anvis/anvis.db >/dev/null
python3 - <<'PY'
import sqlite3, json
db = sqlite3.connect("/var/lib/anvis/anvis.db")
db.execute("INSERT INTO presets(name, level, limits) VALUES (?,?,?)", ("nano", 16, json.dumps({"limit_quota": "2048", "limit_webdomains": "1", "limit_shell": "on"})))
db.execute("INSERT INTO presets(name, level, limits) VALUES (?,?,?)", ("pro", 16, json.dumps({"limit_quota": "20480", "limit_webdomains": "10", "limit_shell": "on"})))
db.commit()
PY
ANVIS_DB=/var/lib/anvis/anvis.db ANVIS_AGENT_SOCKET=/run/anvis/agent.sock ANVIS_QUOTA_MOUNT=off \
ANVIS_LISTEN=0.0.0.0:1600 ANVIS_ALLOW_PUBLIC_LISTEN=1 runuser -u anvis -- /usr/sbin/anvisd >/var/log/anvisd.log 2>&1 &
sleep 1; touch /ready; sleep infinity
