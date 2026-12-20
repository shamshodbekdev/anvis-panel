#!/usr/bin/env bash
# Inside a privileged throw-away container (its own network namespace, never the host's):
# a stand-in "anvis0" bridge with a "container" namespace behind it, and an "internet"
# namespace routed through this one. Run by firewall-it.sh.
# The checks are strings run by ok() and no(): their functions and $ run there.
# shellcheck disable=SC2016,SC2329
set -uo pipefail
fail=0
ok() { if eval "$2" >/tmp/out 2>&1; then echo "PASS $1"; else echo "FAIL $1: $(head -c 300 /tmp/out)"; fail=1; fi; }
no() { if eval "$2" >/tmp/out 2>&1; then echo "FAIL $1: reached"; fail=1; else echo "PASS $1"; fi; }

sysctl -qw net.ipv4.ip_forward=1
# Docker's own place, as Docker makes it
iptables -w -N DOCKER-USER; iptables -w -A DOCKER-USER -j RETURN; iptables -w -I FORWARD -j DOCKER-USER
# the containers' bridge and a container
ip link add anvis0 type bridge && ip addr add 10.77.0.1/24 dev anvis0 && ip link set anvis0 up
ip netns add box && ip link add vbox type veth peer name eth0 netns box
ip link set vbox master anvis0 up
ip -n box addr add 10.77.0.2/24 dev eth0 && ip -n box link set eth0 up && ip -n box link set lo up
ip -n box route add default via 10.77.0.1
# "the internet": another namespace behind a link of this one
ip netns add net && ip link add vnet type veth peer name eth0 netns net
ip addr add 10.88.0.1/24 dev vnet && ip link set vnet up
ip -n net addr add 10.88.0.2/24 dev eth0 && ip -n net link set eth0 up && ip -n net link set lo up
ip -n net route add default via 10.88.0.1
# services: on the host (a database's port, the panel), and out there (SMTP, submission, web)
serve() { "${@:2}" python3 -c "
import socket, sys
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(('0.0.0.0', $1)); s.listen(8)
while True:
    c, _ = s.accept(); c.sendall(b'hi\n'); c.close()" & }
serve 3306; serve 8080
serve 25 ip netns exec net; serve 587 ip netns exec net; serve 443 ip netns exec net
reach() { ip netns exec box timeout 3 python3 -c "
import socket; s = socket.create_connection(('$1', $2), timeout=2); assert s.recv(3) == b'hi\n'"; }
wait_up() { for _ in $(seq 50); do reach "$@" 2>/dev/null && return 0; sleep 0.1; done; return 1; }

ok "before: the host's database port is reachable" 'wait_up 10.77.0.1 3306'
ok "before: SMTP out there is reachable" 'wait_up 10.88.0.2 25'

ok "apply" '/usr/sbin/anvis-firewall apply'
ok "apply again (idempotent)" '/usr/sbin/anvis-firewall apply && [ "$(iptables -S INPUT | grep -c ANVIS-IN)" = 1 ] && [ "$(iptables -S DOCKER-USER | grep -c ANVIS-FWD)" = 1 ]'
ok "check" '/usr/sbin/anvis-firewall check'
no "a container cannot reach the host's database port" 'reach 10.77.0.1 3306'
no "  nor the host's other services" 'reach 10.77.0.1 8080'
no "  nor the host through its other address" 'reach 10.88.0.1 3306'
no "  nor SMTP out there" 'reach 10.88.0.2 25'
ok "  it reaches submission (587)" 'reach 10.88.0.2 587'
ok "  and the web" 'reach 10.88.0.2 443'
ok "the host itself still reaches its services" 'timeout 3 python3 -c "import socket; socket.create_connection((\"10.77.0.1\", 3306), timeout=2)"'
ok "metadata address refused" 'iptables -S ANVIS-FWD | grep -q "169.254.169.254"'

ok "remove" '/usr/sbin/anvis-firewall remove'
ok "  nothing of it left" '! iptables -S | grep -q ANVIS && iptables -S DOCKER-USER | grep -q RETURN'
ok "  the host is reachable again" 'reach 10.77.0.1 3306'
exit $fail
