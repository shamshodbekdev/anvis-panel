#!/usr/bin/env bash
# A disposable AnvisPanel node for the end-to-end test (runs inside a Rocky Linux 9
# container): anvis-agent as root, anvisd as the unprivileged "anvis" user, two presets.
# STAFF_PW comes from the environment. Never run it on a real server.
set -e
dnf -q -y install python3 procps-ng util-linux nginx httpd openssl >/dev/null 2>&1
groupadd -r anvisweb; useradd -r -M -s /sbin/nologin anvis
# the web servers as the installer leaves them: nginx in front with the vhost layout,
# Apache behind it on the loopback
mkdir -p /etc/nginx/vhosts /etc/nginx/vhosts-includes /etc/httpd/conf/vhosts /usr/share/anvis/disabled
echo "site disabled" > /usr/share/anvis/disabled/index.html
printf 'location /disabled/ {\n\talias /usr/share/anvis/disabled/;\n}\n' > /etc/nginx/vhosts-includes/disabled.conf
sed -i 's|include /etc/nginx/conf.d/\*.conf;|include /etc/nginx/conf.d/*.conf;\n    include /etc/nginx/vhosts/*/*.conf;|' /etc/nginx/nginx.conf
sed -i 's/^Listen 80$/Listen 127.0.0.1:8080/' /etc/httpd/conf/httpd.conf
echo 'IncludeOptional conf/vhosts/*/*.conf' > /etc/httpd/conf.d/zz-anvis.conf
# the challenge webroot: anvisd writes, nginx reads, for every site
mkdir -p /var/lib/anvis/acme-challenge
printf 'location ^~ /.well-known/acme-challenge/ {\n\talias /var/lib/anvis/acme-challenge/;\n}\n' > /etc/nginx/vhosts-includes/letsencrypt.conf
nginx && httpd
mkdir -p /run/anvis /var/www /var/lib/anvis; chown root:anvis /run/anvis; chmod 750 /run/anvis
chown anvis /var/lib/anvis /var/lib/anvis/acme-challenge; chmod 755 /var/lib/anvis /var/lib/anvis/acme-challenge
/usr/sbin/anvis-agent --allow-uid $(id -u anvis) --socket-gid $(id -g anvis) \
  --default-ip 0.0.0.0 --backend-ip 127.0.0.1 2>/var/log/agent.log &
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
ANVIS_ACME_DIRECTORY=https://pebble:14000/dir ANVIS_ACME_INSECURE=1 ANVIS_ACME_EMAIL=admin@e2e-site.uz \
ANVIS_LISTEN=0.0.0.0:1600 ANVIS_ALLOW_PUBLIC_LISTEN=1 runuser -u anvis -- /usr/sbin/anvisd >/var/log/anvisd.log 2>&1 &
sleep 1; touch /ready; sleep infinity
