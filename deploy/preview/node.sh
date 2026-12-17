#!/usr/bin/env bash
# The preview node (inside a Rocky Linux 9 container): a whole hosting node of its own,
# so what visitors do never reaches a real server. First start sets it up; later starts
# only start the services. ADMIN_PW and DEMO_PW come from the environment on first start.
set -e
BIN=/opt/anvis/bin
if [ ! -f /var/lib/anvis/.ready ]; then
  dnf -q -y install python3 procps-ng util-linux nginx httpd openssl zip unzip tar >/dev/null 2>&1
  groupadd -r anvisweb; useradd -r -M -s /sbin/nologin anvis
  mkdir -p /etc/nginx/vhosts /etc/nginx/vhosts-includes /etc/httpd/conf/vhosts /usr/share/anvis/disabled \
           /var/lib/anvis/acme-challenge /run/anvis /var/www
  echo "Bu sayt vaqtincha to'xtatilgan" > /usr/share/anvis/disabled/index.html
  printf 'location /disabled/ {\n\talias /usr/share/anvis/disabled/;\n}\n' > /etc/nginx/vhosts-includes/disabled.conf
  printf 'location ^~ /.well-known/acme-challenge/ {\n\talias /var/lib/anvis/acme-challenge/;\n}\n' > /etc/nginx/vhosts-includes/letsencrypt.conf
  sed -i 's|include /etc/nginx/conf.d/\*.conf;|include /etc/nginx/conf.d/*.conf;\n    include /etc/nginx/vhosts/*/*.conf;|' /etc/nginx/nginx.conf
  sed -i 's/^Listen 80$/Listen 127.0.0.1:8080/' /etc/httpd/conf/httpd.conf
  echo 'IncludeOptional conf/vhosts/*/*.conf' > /etc/httpd/conf.d/zz-anvis.conf
  chown anvis /var/lib/anvis /var/lib/anvis/acme-challenge; chmod 755 /var/lib/anvis /var/lib/anvis/acme-challenge
  echo "$ADMIN_PW" | runuser -u anvis -- $BIN/anvisd staff set admin -db /var/lib/anvis/anvis.db >/dev/null
  python3 - <<'PY'
import sqlite3, json
db = sqlite3.connect("/var/lib/anvis/anvis.db")
for name, quota, sites, cpu, mem in (("nano", "2048", "1", "50", "512"), ("mini", "5120", "3", "50", "512"),
                                     ("pro", "20480", "10", "100", "1024"), ("expert", "51200", "25", "150", "2048")):
    db.execute("INSERT INTO presets(name, level, limits) VALUES (?,?,?)", (name, 16, json.dumps({
        "limit_quota": quota, "limit_webdomains": sites, "limit_shell": "on", "limit_db": sites, "limit_emails": "10",
        "limit_cl_cpu": cpu, "limit_cl_pmem": mem})))
db.commit()
PY
fi
# the services of day 8 (mail, databases, FTP, DNS tables): added to older previews too.
# crond is not started: visitors' jobs are kept, never run.
if [ ! -f /var/lib/anvis/.services ]; then
  dnf -q -y install epel-release dnf-plugins-core >/dev/null 2>&1 && dnf config-manager --set-enabled crb
  dnf -q -y install --allowerasing mysql-server exim dovecot proftpd cronie pdns libcap >/dev/null 2>&1
  dnf -q -y --setopt=tsflags= install pdns-backend-mysql >/dev/null 2>&1
  setcap -r /usr/libexec/mysqld 2>/dev/null || true
  /usr/libexec/mysqld --initialize-insecure --user=mysql
  printf '[client]\nuser=root\nsocket=/var/lib/mysql/mysql.sock\n' > /root/.my.cnf; chmod 600 /root/.my.cnf
  mkdir -p /etc/exim/ssl /var/spool/cron
fi
/usr/libexec/mysqld --user=mysql >>/var/log/mysqld.log 2>&1 &
for _ in $(seq 60); do mysql -e 'SELECT 1' >/dev/null 2>&1 && break; sleep 1; done
if [ ! -f /var/lib/anvis/.services ]; then
  mysql -e 'CREATE DATABASE IF NOT EXISTS powerdns'
  mysql powerdns < "$(ls /usr/share/doc/pdns-backend-mysql*/schema.mysql.sql /usr/share/doc/pdns*/schema.mysql.sql 2>/dev/null | head -1)"
  python3 - <<'PY'
import sqlite3, json
db = sqlite3.connect("/var/lib/anvis/anvis.db")
db.execute("INSERT OR IGNORE INTO presets(name, level, limits) VALUES (?,?,?)", ("reseller-start", 24, json.dumps({
    "limit_users": "10", "limit_quota": "51200", "limit_webdomains": "30", "limit_emails": "100", "limit_db": "30"})))
db.commit()
PY
  touch /var/lib/anvis/.services
fi
mkdir -p /run/anvis; chown root:anvis /run/anvis; chmod 750 /run/anvis
nginx; httpd
$BIN/anvis-agent --allow-uid "$(id -u anvis)" --socket-gid "$(id -g anvis)" \
  --default-ip 0.0.0.0 --backend-ip 127.0.0.1 2>>/var/log/agent.log &
sleep 0.5
# visitors come through the host's nginx, which reaches the container from the docker
# network's gateway and names the visitor in X-Forwarded-For: the network (the gateway
# and Pebble only) is the trusted proxy
PROXIES=$(python3 -c 'import ipaddress,socket; print(ipaddress.ip_network(socket.gethostbyname(socket.gethostname())+"/16", strict=False))')
ANVIS_DB=/var/lib/anvis/anvis.db ANVIS_AGENT_SOCKET=/run/anvis/agent.sock ANVIS_QUOTA_MOUNT=off \
ANVIS_LISTEN=0.0.0.0:1600 ANVIS_ALLOW_PUBLIC_LISTEN=1 ANVIS_TRUSTED_PROXIES="$PROXIES" \
ANVIS_ACME_DIRECTORY=https://pebble:14000/dir ANVIS_ACME_INSECURE=1 ANVIS_ACME_PROBE=off \
ANVIS_DNS_NS=ns1.anvis-preview.uz,ns2.anvis-preview.uz \
  runuser -u anvis -- $BIN/anvisd >>/var/log/anvisd.log 2>&1 &
if [ ! -f /var/lib/anvis/.ready ]; then
  # the customer account, made through the panel itself as the billing system does
  for _ in $(seq 50); do curl -s -o /dev/null http://127.0.0.1:1600/healthz && break; sleep 0.2; done
  python3 - <<'PY'
import os, urllib.parse, urllib.request, json
def call(**p):
    body = urllib.parse.urlencode({"out": "json", "authinfo": "admin:" + os.environ["ADMIN_PW"], **p}).encode()
    doc = json.load(urllib.request.urlopen("http://127.0.0.1:1600/ispmgr", body))["doc"]
    assert "error" not in doc, doc["error"]
call(func="user.edit", sok="ok", name="demo", passwd=os.environ["DEMO_PW"], preset="pro")
call(func="webdomain.edit", sok="ok", name="demo-sayt.uz", owner="demo", email="webmaster@demo-sayt.uz",
     secure="on", ssl_cert="selfsigned", php="on", php_mode="php_mode_lsapi")
PY
  touch /var/lib/anvis/.ready
fi
wait
