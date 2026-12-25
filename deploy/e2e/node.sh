#!/usr/bin/env bash
# A disposable AnvisPanel node for the end-to-end test (runs inside a Rocky Linux 9
# container): anvis-agent as root, anvisd as the unprivileged "anvis" user, two presets.
# STAFF_PW comes from the environment. Never run it on a real server.
set -e
# a mirror that does not answer once is asked again; the last try shows what failed
inst() {
  for _ in 1 2; do dnf -q -y "$@" >/dev/null 2>&1 && return 0; sleep 5; done
  dnf -q -y "$@"
}
inst install epel-release dnf-plugins-core && dnf config-manager --set-enabled crb
inst install --allowerasing python3 procps-ng util-linux zip unzip tar nginx httpd openssl \
  mysql-server exim dovecot proftpd cronie pdns libcap
inst --setopt=tsflags= install pdns-backend-mysql
# MySQL for the databases and PowerDNS's tables (the agent writes zones there; no DNS
# server needs to answer for the pages)
setcap -r /usr/libexec/mysqld 2>/dev/null || true
/usr/libexec/mysqld --initialize-insecure --user=mysql
/usr/libexec/mysqld --user=mysql >/dev/null 2>&1 &
printf '[client]\nuser=root\nsocket=/var/lib/mysql/mysql.sock\n' > /root/.my.cnf; chmod 600 /root/.my.cnf
for _ in $(seq 60); do mysql -e 'SELECT 1' >/dev/null 2>&1 && break; sleep 1; done
mysql -e 'CREATE DATABASE powerdns'
mysql powerdns < "$(ls /usr/share/doc/pdns-backend-mysql*/schema.mysql.sql /usr/share/doc/pdns*/schema.mysql.sql 2>/dev/null | head -1)"
mkdir -p /etc/exim/ssl /var/spool/cron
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
# extra setup of a run that needs more on the node, before the panel starts (deploy/shadow)
if [ -f /node-extra.sh ]; then . /node-extra.sh; fi   # sourced: it uses inst
mkdir -p /run/anvis /var/www /var/lib/anvis; chown root:anvis /run/anvis; chmod 750 /run/anvis
chown anvis /var/lib/anvis /var/lib/anvis/acme-challenge; chmod 755 /var/lib/anvis /var/lib/anvis/acme-challenge
# SITE_IP=auto: sites listen on the container's own address, the one their names resolve to
# on the test network (the shadow run checks DNS before ordering certificates)
[ "${SITE_IP:-}" = auto ] && SITE_IP=$(hostname -I | awk '{print $1}')
/usr/sbin/anvis-agent --allow-uid $(id -u anvis) --socket-gid $(id -g anvis) \
  --default-ip "${SITE_IP:-0.0.0.0}" --backend-ip 127.0.0.1 2>/var/log/agent.log &
sleep 0.3
echo "$STAFF_PW" | runuser -u anvis -- /usr/sbin/anvisd staff set billing -db /var/lib/anvis/anvis.db >/dev/null
python3 - <<'PY'
import sqlite3, json
db = sqlite3.connect("/var/lib/anvis/anvis.db")
db.execute("INSERT INTO presets(name, level, limits) VALUES (?,?,?)", ("nano", 16, json.dumps({"limit_quota": "2048", "limit_webdomains": "1", "limit_shell": "on"})))
db.execute("INSERT INTO presets(name, level, limits) VALUES (?,?,?)", ("pro", 16, json.dumps({"limit_quota": "20480", "limit_webdomains": "10", "limit_shell": "on"})))
db.execute("INSERT INTO presets(name, level, limits) VALUES (?,?,?)", ("full", 16, json.dumps({"limit_quota": "20480", "limit_webdomains": "10",
    "limit_emails": "10", "limit_emaildomains": "5", "limit_db": "5", "limit_ftp_users": "5", "limit_scheduler": "5", "limit_domains": "5",
    "limit_shell": "on", "limit_cl_cpu": "100", "limit_cl_pmem": "1024", "limit_cl_nproc": "40", "limit_cl_io": "4096"})))
db.execute("INSERT INTO presets(name, level, limits) VALUES (?,?,?)", ("rstart", 24, json.dumps({"limit_users": "5", "limit_quota": "51200",
    "limit_webdomains": "20", "limit_emails": "50", "limit_db": "20"})))
db.commit()
PY
ANVIS_DB=/var/lib/anvis/anvis.db ANVIS_AGENT_SOCKET=/run/anvis/agent.sock ANVIS_QUOTA_MOUNT=off \
ANVIS_ACME_DIRECTORY=https://pebble:14000/dir ANVIS_ACME_INSECURE=1 ANVIS_ACME_EMAIL=admin@e2e-site.uz \
ANVIS_DNS_NS=ns1.e2e-host.uz,ns2.e2e-host.uz ANVIS_SITE_IP="${SITE_IP:-}" ANVIS_LISTEN=0.0.0.0:1600 ANVIS_ALLOW_PUBLIC_LISTEN=1 runuser -u anvis -- /usr/sbin/anvisd >/var/log/anvisd.log 2>&1 &
sleep 1; touch /ready; sleep infinity
