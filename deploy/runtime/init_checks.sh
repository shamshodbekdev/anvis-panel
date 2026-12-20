#!/usr/bin/env bash
# Inside a container that runs anvis-init with apps-it.json (runtime-it.sh), as the account.
# The checks are strings run by ok() (and up()): their $ expand inside the container.
# shellcheck disable=SC2016,SC2329
set -uo pipefail
fail=0
ok() { if eval "$2" >/tmp/out 2>&1; then echo "PASS $1"; else echo "FAIL $1: $(head -c 400 /tmp/out)"; fail=1; fi; }
# what anvis-init has started (it starts within a second; allow a slow runner 60)
up() { for _ in $(seq 120); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.5; done; return 1; }

ok "PHP 8.3 and 7.4 FPM sockets" 'up "[ -S $HOME/.anvis/run/php83.sock ] && [ -S $HOME/.anvis/run/php74.sock ]"'
mkdir -p "$HOME/www"; echo '<?php echo "fpm ", PHP_VERSION;' > "$HOME/www/i.php"
ok "PHP 7.4 answers" 'python3 /tmp/fcgi_probe.py "$HOME/.anvis/run/php74.sock" "$HOME/www/i.php" | grep -q "fpm 7.4"'
ok "the web server reaches the socket, not the list" '[ "$(stat -c %a "$HOME/.anvis/run")" = 711 ]'
ok "Redis of its own" 'up "redis-cli -s $HOME/.anvis/run/redis.sock ping | grep -q PONG"'
ok "a Python app on its version" 'up "grep -q \"(3, 11)\" $HOME/logs/apps/bot.log"'
ok "a Node.js app on its socket" 'up "[ -S $HOME/.anvis/run/web.sock ]" && curl -s --unix-socket "$HOME/.anvis/run/web.sock" http://x/ | grep -q "node v20"'
ok "status" 'anvis-init ctl status > /tmp/st && python3 -c "
import json; p={x[\"name\"]: x for x in json.load(open(\"/tmp/st\"))[\"procs\"]}
assert sorted(p) == [\"bot\", \"php74\", \"php83\", \"redis\", \"web\"], sorted(p)
assert all(x[\"running\"] for x in p.values())"'
pid=$(anvis-init ctl status | python3 -c 'import json,sys; print([x["pid"] for x in json.load(sys.stdin)["procs"] if x["name"]=="bot"][0])')
kill -9 "$pid"
ok "a stopped app starts again" 'up "anvis-init ctl status | python3 -c \"import json,sys; b=[x for x in json.load(sys.stdin)[\\\"procs\\\"] if x[\\\"name\\\"]==\\\"bot\\\"][0]; assert b[\\\"running\\\"] and b[\\\"restarts\\\"]==1\""'
ok "restart on request" 'anvis-init ctl restart web && up "[ -S $HOME/.anvis/run/web.sock ] && curl -s --unix-socket $HOME/.anvis/run/web.sock http://x/ | grep -q node"'
ok "an unknown program is refused" '! anvis-init ctl restart nothing'
ok "logs in the home" '[ -s "$HOME/logs/apps/bot.log" ] && grep -q "exited with -9" "$HOME/logs/apps/bot.log"'
exit $fail
