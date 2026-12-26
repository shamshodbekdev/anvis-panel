#!/usr/bin/env bash
# AnvisPanel installer for a fresh AlmaLinux / Rocky Linux 9 server (docs/INSTALL.md):
#
#   curl -fsSL https://raw.githubusercontent.com/shamshodbekdev/anvis-panel/main/deploy/install.sh | bash
#
#   install.sh [--hostname panel.example.com] [--db mariadb|mysql] [--yes]
#              [--release DIR|URL] [--pubkey KEY]      (a given release; its key, for tests)
#
# It checks the system and stops with a clear message instead of guessing; installs the web
# stack (nginx in front, Apache behind on 127.0.0.1:8080, PHP-FPM) in the layout AnvisPanel
# manages, MariaDB (or MySQL) and fail2ban; then AnvisPanel itself from its signed release
# (the signature is checked with the project's key before anything is used), its user, units
# and the panel's site on port 1455; makes the first administrator and starts everything.
# Run again, it changes nothing that is already in place.
set -euo pipefail

REPO=shamshodbekdev/anvis-panel
# the project's release key (internal/release.PublicKey; a test keeps the copies equal)
RELEASE_KEY=6gzYLzgKK6jFy9PR2cYiTaAp97buCfhMkDKAw+p6ywY=
BIN=/usr/sbin
ETC=/etc/anvis
LIB=/var/lib/anvis
UNITS=/etc/systemd/system
PANEL_PORT=1455   # AnvisPanel's own port

host="" db=mariadb release="" key=$RELEASE_KEY yes=0
say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
ok() { printf 'ok    %s\n' "$*"; }
usage() { sed -n '2,14p' "$0" 2>/dev/null | sed 's/^# \{0,1\}//'; exit "${1:-0}"; }

while [ $# -gt 0 ]; do
  case $1 in
    --hostname) host=${2:?}; shift 2 ;;
    --db) db=${2:?}; shift 2 ;;
    --release) release=${2:?}; shift 2 ;;
    --pubkey) key=${2:?}; shift 2 ;;
    --yes|--unattended) yes=1; shift ;;
    --adopt) die "an ISPmanager server moves with anvis-cutover (docs/CUTOVER.md), not with this installer" ;;
    -h|--help) usage 0 ;;
    *) die "unknown option $1 (install.sh --help)" ;;
  esac
done
case $db in mariadb|mysql) ;; *) die "--db: mariadb or mysql" ;; esac

# ---- checks ---------------------------------------------------------------------------------
checks() {
  [ "$(id -u)" = 0 ] || die "run as root"
  [ -r /etc/os-release ] || die "no /etc/os-release: not a supported system"
  local id ver
  id=$(awk -F= '$1 == "ID" {gsub(/"/, "", $2); print $2}' /etc/os-release)
  ver=$(awk -F= '$1 == "VERSION_ID" {gsub(/"/, "", $2); print $2}' /etc/os-release)
  case $id in
    almalinux|rocky) ;;
    cloudlinux) die "CloudLinux: an existing ISPmanager server moves with anvis-cutover (docs/CUTOVER.md)" ;;
    *) die "$id $ver is not supported yet: AlmaLinux 9 or Rocky Linux 9 (docs/INSTALL.md)" ;;
  esac
  [ "${ver%%.*}" = 9 ] || die "$id $ver: version 9 is needed"
  [ "$(uname -m)" = x86_64 ] || die "$(uname -m): x86_64 is needed"
  local mem; mem=$(awk '/^MemTotal:/ {print $2}' /proc/meminfo)
  [ "${mem:-0}" -ge 900000 ] || die "$((mem / 1024)) MB of memory: at least 1 GB is needed"
  local d
  for d in /usr/local/mgr5:ISPmanager /usr/local/cpanel:cPanel /usr/local/directadmin:DirectAdmin \
           /usr/local/hestia:HestiaCP /usr/local/vesta:VestaCP /usr/local/psa:Plesk; do
    [ ! -e "${d%%:*}" ] || die "${d#*:} is installed (${d%%:*}): AnvisPanel installs on a server without another panel"
  done
  local p who
  command -v ss >/dev/null || dnf -q -y install iproute >/dev/null 2>&1 || die "no ss (iproute) to check the ports"
  for p in 80 443 $PANEL_PORT; do
    who=$(ss -ltnpH "sport = :$p" 2>/dev/null | sed -n 's/.*users:(("\([^"]*\)".*/\1/p' | head -n1 || true)
    [ -z "$who" ] || [ "$who" = nginx ] || die "port $p is taken by $who"
  done
  [ -n "$host" ] || host=$(hostname -f 2>/dev/null || hostname)
  host=$(printf '%s' "$host" | tr '[:upper:]' '[:lower:]')
  [[ $host =~ ^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$ ]] ||
    die "the host name \"$host\" is not a full domain name: give one with --hostname panel.example.com"
  ok "system: $id $ver, $((mem / 1024)) MB, host name $host"
}

# ---- the stack ------------------------------------------------------------------------------
svc() { systemctl enable --now "$@" >/dev/null 2>&1 || systemctl start "$@"; }

stack() {
  say "== packages"
  dnf -q -y install epel-release >/dev/null 2>&1 || true
  local dbpkg=mariadb-server dbsvc=mariadb
  [ "$db" = mysql ] && dbpkg=mysql-server dbsvc=mysqld
  local extra=""
  command -v curl >/dev/null || extra=curl   # a minimal curl may be there: never both
  # shellcheck disable=SC2086
  dnf -q -y install nginx httpd php-fpm php-cli php-mysqlnd openssl tar gzip iproute logrotate "$dbpkg" $extra >/dev/null ||
    die "dnf could not install the web stack"
  dnf -q -y install fail2ban >/dev/null 2>&1 || say "note  fail2ban not installed (EPEL unreachable?)"
  ok "nginx, Apache, PHP-FPM, $dbpkg"

  say "== layout"
  install -d -m 0755 /etc/nginx/vhosts /etc/nginx/vhosts-includes /etc/nginx/vhosts-resources \
    /etc/httpd/conf/vhosts /var/www/httpd-logs /usr/share/anvis/disabled
  install -d -m 0711 /var/www/httpd-cert
  getent group anvisweb >/dev/null || groupadd -r anvisweb
  grep -q 'include /etc/nginx/vhosts/\*/\*.conf;' /etc/nginx/nginx.conf ||
    sed -i 's#^\(\s*\)include /etc/nginx/conf.d/\*.conf;#&\n\1include /etc/nginx/vhosts/*/*.conf;#' /etc/nginx/nginx.conf
  grep -q 'include /etc/nginx/vhosts/\*/\*.conf;' /etc/nginx/nginx.conf || die "nginx.conf: could not add the sites' include"
  # Apache serves PHP behind nginx, on loopback only
  sed -i 's/^Listen 80$/Listen 127.0.0.1:8080/' /etc/httpd/conf/httpd.conf
  [ -f /etc/httpd/conf.d/zz-anvis.conf ] || echo 'IncludeOptional conf/vhosts/*/*.conf' > /etc/httpd/conf.d/zz-anvis.conf
  [ -f /usr/share/anvis/disabled/index.html ] || echo 'This site is disabled.' > /usr/share/anvis/disabled/index.html
  printf 'location /disabled/ {\n\talias /usr/share/anvis/disabled/;\n}\n' > /etc/nginx/vhosts-includes/disabled.conf
  # every site's traffic, one line a request (counted by the panel: agent web.traffic)
  echo "log_format anvis_traffic '\$server_name \$request_length \$bytes_sent';" > /etc/nginx/conf.d/anvis-traffic-format.conf
  echo 'access_log /var/log/nginx/anvis-traffic.log anvis_traffic;' > /etc/nginx/vhosts-includes/anvis-traffic.conf
  # every site's logs rotate daily (agent: one file per site in /etc/logrotate.d/web)
  install -d -m 0700 /etc/logrotate.d/web
  grep -qx 'include /etc/logrotate.d/web' /etc/logrotate.conf || echo 'include /etc/logrotate.d/web' >> /etc/logrotate.conf
  # Let's Encrypt challenges of every site and of the panel come from anvisd's webroot
  printf 'location ^~ /.well-known/acme-challenge/ {\n\talias %s/acme-challenge/;\n}\n' "$LIB" > /etc/nginx/vhosts-includes/letsencrypt.conf
  cat > /etc/nginx/conf.d/anvis-acme.conf <<EOF
# AnvisPanel: the panel's own host name answers Let's Encrypt on port 80 (install.sh)
server {
	listen 80;
	server_name $host;
	include /etc/nginx/vhosts-includes/letsencrypt.conf;
	location / { return 404; }
}
EOF
  if command -v getenforce >/dev/null && [ "$(getenforce)" = Enforcing ]; then
    setsebool -P httpd_can_network_connect 1   # nginx to anvisd and Apache on loopback
    ok "SELinux: nginx may reach the panel"
  fi
  svc "$dbsvc"; svc php-fpm; svc httpd; svc nginx
  if [ -d /etc/fail2ban/jail.d ]; then
    # the panel's failed sign-ins (anvisd's JSON log): anvisd refuses a name after 5 and an
    # address after 30 itself; this bans an address spraying names, recidive repeat offenders
    cat > /etc/fail2ban/filter.d/anvisd.conf <<'EOF'
# AnvisPanel's failed sign-ins (install.sh)
[Definition]
failregex = "msg":"sign-in failed".*"ip":"<HOST>"
ignoreregex =
journalmatch = _SYSTEMD_UNIT=anvisd.service
EOF
    cat > /etc/fail2ban/jail.d/92-anvisd.local <<EOF
# AnvisPanel's sign-ins (install.sh): 443 for browsers, $PANEL_PORT for programs
[anvisd]
enabled  = true
backend  = systemd
filter   = anvisd
port     = 443,$PANEL_PORT
maxretry = 10
findtime = 15m
bantime  = 1h
EOF
  fi
  systemctl list-unit-files fail2ban.service >/dev/null 2>&1 && svc fail2ban || true
  ok "services running"
}

# ---- AnvisPanel -----------------------------------------------------------------------------
verify_release() {
  local dir=$1 key=$2 t
  t=$(mktemp -d)
  { printf '\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00'; printf '%s' "$key" | base64 -d; } > "$t/pub.der"
  openssl pkey -pubin -inform DER -in "$t/pub.der" -out "$t/pub.pem" 2>/dev/null || { rm -rf "$t"; die "the release key is not an Ed25519 key"; }
  [ "$(head -n1 "$dir/SHA256SUMS.sig")" = anvis-release-signature-v1 ] || { rm -rf "$t"; die "SHA256SUMS.sig: unknown format"; }
  sed -n 2p "$dir/SHA256SUMS.sig" | base64 -d > "$t/sig" 2>/dev/null || true
  if ! openssl pkeyutl -verify -pubin -inkey "$t/pub.pem" -rawin -in "$dir/SHA256SUMS" -sigfile "$t/sig" >/dev/null 2>&1; then
    rm -rf "$t"; die "the release's signature does not verify: refusing it"
  fi
  rm -rf "$t"
  (cd "$dir" && sha256sum --quiet -c SHA256SUMS) || die "a release file does not match its signed checksum"
}

fetch_release() { # SRC DEST: a directory, or a URL of one (…/releases/download/vX.Y.Z/)
  local src=$1 dest=$2 f
  if [ -d "$src" ]; then cp "$src"/SHA256SUMS "$src"/SHA256SUMS.sig "$dest"/
  else
    for f in SHA256SUMS SHA256SUMS.sig; do curl -fsSL -o "$dest/$f" "${src%/}/$f" || die "download ${src%/}/$f"; done
  fi
  f=$(awk '{print $2}' "$dest/SHA256SUMS" | grep -E '^anvis-[0-9][^/]*-linux-amd64\.tar\.gz$' | head -n1)
  [ -n "$f" ] || die "no linux-amd64 archive in the release"
  if [ -d "$src" ]; then cp "$src/$f" "$dest/"; else curl -fsSL -o "$dest/$f" "${src%/}/$f" || die "download $f"; fi
  # only the archive is checked against the list: keep the list to it
  grep -E "  $f\$" "$dest/SHA256SUMS" > "$dest/archive.sum"
  printf '%s\n' "$f"
}

public_ip() { ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "src") {print $(i + 1); exit}}'; }

write_units() {
  cat > "$UNITS/anvisd.service" <<'UNIT'
# The control plane: the panel, its API (/ispmgr) and jobs, as the unprivileged user anvis.
# Privileged work goes to anvis-agent; anvisd needs no capabilities.
[Unit]
Description=AnvisPanel control plane
Documentation=https://github.com/shamshodbekdev/anvis-panel
After=network-online.target anvis-agent.service
Wants=network-online.target anvis-agent.service

[Service]
Type=simple
User=anvis
Group=anvis
EnvironmentFile=/etc/anvis/anvisd.env
ExecStart=/usr/sbin/anvisd
Restart=on-failure
RestartSec=2
TimeoutStopSec=30

StateDirectory=anvis
# nginx reads the ACME challenges under it; the database itself is 0600 (UMask)
StateDirectoryMode=0755
# nginx's socket to the panel (ANVIS_PROXY_SOCKET)
RuntimeDirectory=anvisd
RuntimeDirectoryMode=0755
UMask=0077
NoNewPrivileges=yes
CapabilityBoundingSet=
AmbientCapabilities=
ProtectSystem=strict
ReadWritePaths=/var/lib/anvis
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources

[Install]
WantedBy=multi-user.target
UNIT
  cat > "$UNITS/anvis-agent.service" <<'UNIT'
# The node agent: the only part of AnvisPanel that runs as root. It serves anvisd over
# /run/anvis/agent.sock (group anvis) and accepts only the uids in its arguments.
[Unit]
Description=AnvisPanel node agent
Documentation=https://github.com/shamshodbekdev/anvis-panel
After=network-online.target lxcfs.service
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=/etc/anvis/agent.env
ExecStart=/usr/sbin/anvis-agent $ANVIS_AGENT_ARGS
RuntimeDirectory=anvis
# anvisd (another user) reaches the socket inside; the socket itself is 0660, group anvis
RuntimeDirectoryMode=0755
RuntimeDirectoryPreserve=yes
Restart=on-failure
RestartSec=2
# sites keep serving when the agent stops: it only changes the node when asked
KillMode=mixed
TimeoutStopSec=30

[Install]
WantedBy=multi-user.target
UNIT
  chmod 0644 "$UNITS/anvisd.service" "$UNITS/anvis-agent.service"
}

# the release first: one its key did not sign changes nothing on the server
get_release() {
  say "== release"
  command -v openssl >/dev/null || dnf -q -y install openssl >/dev/null 2>&1 || die "no openssl to check the release"
  t=$(mktemp -d)
  # shellcheck disable=SC2064
  trap "rm -rf '$t'" EXIT
  [ -n "$release" ] || release=https://github.com/$REPO/releases/latest/download/
  fetch_release "$release" "$t"
  verify_release "$t" "$key"
  ok "release signature and checksums"
}

panel() {
  say "== AnvisPanel"
  local archive; archive=$(awk '{print $2}' "$t/SHA256SUMS" | grep -E '^anvis-[0-9][^/]*-linux-amd64\.tar\.gz$' | head -n1)
  mkdir "$t/x" && tar -xzf "$t/$archive" -C "$t/x" anvisd anvis-agent anvisctl
  local b
  for b in anvisd anvis-agent anvisctl; do install -m 0755 "$t/x/$b" "$BIN/$b.new" && mv -f "$BIN/$b.new" "$BIN/$b"; done
  ok "programs: $("$BIN/anvisd" -version) (signature checked)"

  id anvis >/dev/null 2>&1 || useradd -r -M -d "$LIB" -s /sbin/nologin anvis
  install -d -m 0755 -o anvis -g anvis "$LIB" "$LIB/acme-challenge"
  install -d -m 0750 -o root -g anvis "$ETC"
  install -d -m 0700 "$ETC/tls"
  write_units
  local ip quota; ip=$(public_ip || true)
  quota=off
  grep -Eq 'usrquota|uquota|prjquota|pquota' <<< "$(findmnt -no OPTIONS / 2>/dev/null)" && quota=/
  if [ ! -f "$ETC/agent.env" ]; then
    { echo "# anvis-agent's arguments (see anvis-agent --help)"
      echo "ANVIS_AGENT_ARGS=--allow-uid $(id -u anvis) --socket-gid $(id -g anvis) --default-ip ${ip:-0.0.0.0} --backend-ip 127.0.0.1 --ssh-socket /run/anvis/ssh.sock --mail-dir /run/anvis-mail"
    } > "$ETC/agent.env"
    chmod 0640 "$ETC/agent.env"; chgrp anvis "$ETC/agent.env"
  fi
  if [ ! -f "$ETC/anvisd.env" ]; then
    { echo "# anvisd's settings (docs/INSTALL.md)"
      echo "ANVIS_LISTEN=127.0.0.1:1600"
      echo "ANVIS_DB=$LIB/anvis.db"
      echo "ANVIS_AGENT_SOCKET=/run/anvis/agent.sock"
      echo "ANVIS_QUOTA_MOUNT=$quota"
      [ -z "$ip" ] || echo "ANVIS_SITE_IP=$ip"
    } > "$ETC/anvisd.env"
    chmod 0640 "$ETC/anvisd.env"; chgrp anvis "$ETC/anvisd.env"
  fi
  # nginx's own socket to anvisd: only there is its X-Real-IP believed (by its user, which
  # the kernel names), and the TCP port then believes no one's: a local program reaching
  # 127.0.0.1:1600 cannot pose as another address. Added to an earlier install's file too.
  # Under SELinux (enforcing) nginx may not connect to another service's socket: there it
  # stays on TCP, and the installer says so.
  upstream=unix:/run/anvisd/http.sock
  if command -v getenforce >/dev/null && [ "$(getenforce)" = Enforcing ]; then
    upstream=127.0.0.1:1600
    say "note  SELinux enforcing: nginx reaches the panel on 127.0.0.1:1600 (local programs there can name any address)"
  else
    ngx_user=$(awk '$1 == "user" {sub(/;$/, "", $2); print $2; exit}' /etc/nginx/nginx.conf 2>/dev/null || true)
    grep -q '^ANVIS_PROXY_SOCKET=' "$ETC/anvisd.env" || echo "ANVIS_PROXY_SOCKET=/run/anvisd/http.sock" >> "$ETC/anvisd.env"
    grep -q '^ANVIS_PROXY_USER=' "$ETC/anvisd.env" || echo "ANVIS_PROXY_USER=${ngx_user:-nginx}" >> "$ETC/anvisd.env"
  fi
  # the panel's certificate: self-signed for a week, so anvisd orders a real one for the host
  # name at once (as soon as the name points here: it probes first)
  if [ ! -f "$ETC/tls/panel.crt" ]; then
    openssl req -x509 -newkey rsa:2048 -nodes -days 7 -subj "/CN=$host" -addext "subjectAltName=DNS:$host" \
      -keyout "$ETC/tls/panel.key" -out "$ETC/tls/panel.crt" 2>/dev/null
    chmod 0600 "$ETC/tls/panel.key" "$ETC/tls/panel.crt"
  fi
  cat > /etc/nginx/conf.d/anvis-panel.conf <<EOF
# AnvisPanel on port $PANEL_PORT (install.sh)
# the path without its query: programs send sessions (auth=) and one-time keys (key=) there
log_format anvis_panel '\$remote_addr - - [\$time_local] "\$request_method \$uri \$server_protocol" \$status \$body_bytes_sent "\$http_user_agent"';
server {
	listen $PANEL_PORT ssl;
	server_name _;
	ssl_certificate $ETC/tls/panel.crt;
	ssl_certificate_key $ETC/tls/panel.key;
	ssl_protocols TLSv1.2 TLSv1.3;
	# forward secrecy and AEAD only (nginx's default list keeps CBC with SHA-1)
	ssl_ciphers ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384:ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305;
	ssl_session_tickets off;
	access_log /var/log/nginx/anvis-panel.access.log anvis_panel;
	client_max_body_size 512m;
	proxy_read_timeout 300s;
	location / {
		proxy_pass http://$upstream;
		proxy_set_header Host \$host:\$server_port;
		proxy_set_header X-Real-IP \$remote_addr;  # never the client's own: the panel believes it
		proxy_set_header X-Forwarded-For \$remote_addr;
		proxy_set_header X-Forwarded-Proto https;
		proxy_request_buffering off;
	}
}
EOF
  nginx -t >/dev/null 2>&1 || { nginx -t || true; die "nginx refused the panel's site"; }

  # the first administrator (once): the password is kept for root only
  if [ ! -f /root/anvis-admin-password ]; then
    local pw; pw=$(openssl rand -base64 18 | tr -d '/+=' | cut -c1-20)
    printf '%s\n' "$pw" | runuser -u anvis -- "$BIN/anvisd" staff set admin -db "$LIB/anvis.db" >/dev/null
    (umask 077; printf 'user admin\npassword %s\n' "$pw" > /root/anvis-admin-password)
    created=1
  fi

  # servers that stop on a failure are started again (deploy/systemd/anvis-restart.conf)
  local u
  for u in nginx httpd php-fpm mariadb mysqld fail2ban; do
    [ -f "/usr/lib/systemd/system/$u.service" ] || continue
    install -d -m 0755 "/etc/systemd/system/$u.service.d"
    cat > "/etc/systemd/system/$u.service.d/anvis-restart.conf" <<'EOF'
# AnvisPanel: a server that stops on a failure is started again (the previous panel's service
# monitor did this). Installed as <unit>.service.d/anvis-restart.conf for the node's servers.
[Unit]
StartLimitIntervalSec=300
StartLimitBurst=5

[Service]
Restart=on-failure
RestartSec=5
EOF
  done
  systemctl daemon-reload
  svc anvis-agent.service; svc anvisd.service
  systemctl reload nginx
  local i
  for i in $(seq 60); do
    curl -skf -o /dev/null "https://127.0.0.1:$PANEL_PORT/healthz" && break
    [ "$i" = 60 ] && die "the panel does not answer on port $PANEL_PORT (journalctl -u anvisd)"
    sleep 1
  done
  ok "the panel answers on port $PANEL_PORT"
}

created=0 t=""
checks
if [ "$yes" = 0 ] && [ -t 0 ]; then
  printf 'Install AnvisPanel on %s? [y/N] ' "$host"
  read -r a; case $a in y|Y|yes) ;; *) die "stopped" ;; esac
fi
get_release
stack
panel
say ""
say "AnvisPanel is ready: https://$host:$PANEL_PORT/"
if [ "$created" = 1 ]; then
  say "Administrator: admin; the password is in /root/anvis-admin-password (root only)."
fi
say "The first sign-in opens the setup wizard. The certificate is self-signed until the host"
say "name points here; then the panel orders one from Let's Encrypt by itself."
