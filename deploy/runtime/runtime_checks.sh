#!/usr/bin/env bash
# Run inside the container as the account (runtime-it.sh). The checks are strings run by
# ok(): their $ expand there, inside the container.
# shellcheck disable=SC2016
set -uo pipefail
fail=0
ok() { if eval "$2" >/tmp/out 2>&1; then echo "PASS $1"; else echo "FAIL $1: $(head -c 300 /tmp/out)"; fail=1; fi; }
# waits for a condition instead of a fixed time (a loaded machine is slower, not wrong)
# shellcheck disable=SC2329 # called from the strings ok() runs
up() { for _ in $(seq 120); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.5; done; return 1; }
cd "$HOME" || exit 1

ok "runs as the account" '[ "$(id -u)" = 4242 ]'
ok "no capabilities" 'grep -q "^CapEff:\s*0000000000000000$" /proc/self/status'
ok "no privilege gain" 'grep -q "^NoNewPrivs:\s*1$" /proc/self/status'
ok "no setuid programs" '[ -z "$(find / -xdev -perm /6000 -type f 2>/dev/null)" ]'
ok "the image is read-only" '! touch /usr/local/bin/x'
ok "SFTP and rsync for SSH sessions" '[ -x /usr/libexec/openssh/sftp-server ] && rsync --version >/dev/null'
ok "only its own processes" '[ "$(ps -e --no-headers | wc -l)" -lt 12 ]'
ok "the home is writable" 'touch "$HOME/w" && rm "$HOME/w"'

for v in 7.4 8.0 8.1 8.2 8.3 8.4 8.5; do
  ok "PHP $v" '[ "$(/opt/remi/php${v/./}/root/usr/bin/php -r "echo PHP_MAJOR_VERSION.\".\".PHP_MINOR_VERSION;")" = "'$v'" ]'
done
ok "PHP has mysqli, pdo_pgsql, gd, intl, redis, imagick, zip, opcache" \
  'mods=$(/opt/remi/php83/root/usr/bin/php -m) && for m in mysqli pdo_pgsql gd intl redis imagick zip "Zend OPcache"; do grep -qx "$m" <<< "$mods" || exit 1; done'

# PHP-FPM as the account, its socket in the home, answering a FastCGI request
mkdir -p "$HOME/.anvis/run" "$HOME/www"
echo '<?php echo "fpm ", PHP_VERSION, " ", get_current_user();' > "$HOME/www/index.php"
cat > "$HOME/.anvis/php83-fpm.conf" <<CONF
[global]
pid = /tmp/php83-fpm.pid
error_log = /proc/self/fd/2
daemonize = yes
[u1]
listen = $HOME/.anvis/run/php83.sock
pm = ondemand
pm.max_children = 4
CONF
ok "PHP-FPM starts as the account" '/opt/remi/php83/root/usr/sbin/php-fpm -y "$HOME/.anvis/php83-fpm.conf" && up "[ -S \"\$HOME/.anvis/run/php83.sock\" ]"'
ok "PHP-FPM answers" 'python3 /tmp/fcgi_probe.py "$HOME/.anvis/run/php83.sock" "$HOME/www/index.php" | grep -q "fpm 8.3"'

for v in 3.9 3.11 3.12 3.14; do ok "Python $v with venv" 'python'$v' -m venv /tmp/venv'$v' && /tmp/venv'$v'/bin/python -c "import ssl, sqlite3, ctypes"'; done
for v in 18 20 22 24; do ok "Node.js $v with npm" 'PATH=/opt/node/'$v'/bin:$PATH; node -e "process.exit(process.versions.node.split(\".\")[0] === \"'$v'\" ? 0 : 1)" && npm --version'; done
ok "node, npm, php without a login shell" 'node --version && npm --version && php --version'
ok "npm installs into the home" 'mkdir -p "$HOME/app" && cd "$HOME/app" && npm init -y && [ -f package.json ]' 
ok "yarn and pnpm" '/opt/node/22/bin/yarn --version && /opt/node/22/bin/pnpm --version'
ok "Go builds a program" 'mkdir -p /tmp/g && printf "package main\nimport \"fmt\"\nfunc main(){fmt.Println(\"go ok\")}\n" > /tmp/g/m.go && cd /tmp/g && GOCACHE="$HOME/.cache/go" GOPATH="$HOME/go" go run m.go | grep -q "go ok"'
ok "Ruby, Perl" 'ruby -e "exit 0" && perl -e "exit 0"'
ok "composer, wp-cli, git" 'composer --version && /opt/remi/php83/root/usr/bin/php /usr/local/bin/wp --version && git --version'
ok "a C extension builds (gcc)" 'echo "int main(){return 0;}" > /tmp/c.c && gcc -o /tmp/c /tmp/c.c && /tmp/c'
ok "Redis on a socket in the home" 'redis-server --port 0 --unixsocket "$HOME/.anvis/run/redis.sock" --daemonize yes --dir /tmp --maxmemory 32mb && up "[ \"\$(redis-cli -s \"\$HOME/.anvis/run/redis.sock\" ping)\" = PONG ]"'
ok "SQLite" 'sqlite3 /tmp/t.db "create table t(x); insert into t values(1); select x from t;" | grep -qx 1'
ok "anvis-use php 8.1 in a login shell" 'anvis-use php 8.1 && bash -lc "php -r \"echo PHP_VERSION;\"" | grep -q "^8\.1\."'
ok "anvis-use python 3.11" 'anvis-use python 3.11 && bash -lc "python3 --version" | grep -q "3\.11"'
ok "anvis-use node 20" 'anvis-use node 20 && bash -lc "node --version" | grep -q "^v20\."'
ok "anvis-use refuses a missing version" '! anvis-use php 5.6'
ok "a process limit holds" '[ "$(cat /sys/fs/cgroup/pids.max 2>/dev/null || cat /sys/fs/cgroup/pids/pids.max)" = 200 ]'
# a site from the previous panel: its program with the venv beside it, the socket as SOCKET
mkdir -p "$HOME/pysite" && printf 'import os, sys\nprint(sys.prefix, os.environ.get("SOCKET"), sys.argv[1:])\n' > "$HOME/pysite/server.py"
ok "anvis-python without a venv" '(cd "$HOME/pysite" && ANVIS_SOCKET=/tmp/s.sock anvis-python server.py a1) | grep -q "^/usr.* /tmp/s.sock \[.a1.\]"'
ok "anvis-python with its venv" '(cd "$HOME/pysite" && python3 -m venv .venv && anvis-python server.py) | grep -q "^$HOME/pysite/.venv None"'
# sendmail is the node's mail gate's client; without the gate a temporary failure, as sendmail
ok "sendmail without the mail gate: a temporary failure" 'printf "Subject: t\n\nx\n" | /usr/sbin/sendmail -t; test $? -eq 75'
exit $fail
