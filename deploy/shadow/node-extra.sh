#!/usr/bin/env bash
# Shadow run, on the node before the panel starts (sourced by deploy/e2e/node.sh): what the
# live server has besides the panel. Runs as root inside the disposable container.
set -e
# two PHP builds where the panel looks for them; they answer the version probe only (the
# sites' PHP is not executed in this run)
for v in 7.4.33 8.3.14; do
  d=/opt/alt/php$(echo "$v" | cut -d. -f1,2 | tr -d .)/usr/bin
  mkdir -p "$d"; printf '#!/bin/sh\necho %s\n' "$v" > "$d/php"; chmod 755 "$d/php"
done
inst install zip unzip tar   # deploy/e2e/node.sh, which sources this file
# the mobile panel's file agent, as on the live server: root, its socket readable by the
# panel's group only
groupadd -r mobilefs; useradd -r -M -s /sbin/nologin -G mobilefs mobile
mkdir -p /run/xosting-fsagent
# the shadow run's shared state: written by the hosting service's container (another uid)
chmod 1777 /run/shadow
FSAGENT_KEY="$FSAGENT_KEY" FSAGENT_SOCKET_GID=$(getent group mobilefs | cut -d: -f3) \
  /mobile/fsagent >/var/log/fsagent.log 2>&1 &
# hosting-service's account list, which the mobile panel asks for every request
runuser -u mobile -- python3 /shadow/accounts.py >/var/log/accounts.log 2>&1 &
# the mobile panel itself, pointed at AnvisPanel instead of the old panel
JWT_SECRET="$JWT_SECRET" FSAGENT_KEY="$FSAGENT_KEY" PANEL_ADDR=127.0.0.1:8090 \
  HOSTING_SERVICE_URL=http://127.0.0.1:8000 ISPMANAGER_URL=http://127.0.0.1:1600 \
  ISPMANAGER_USERNAME=billing ISPMANAGER_PASSWORD="$STAFF_PW" \
  runuser -u mobile -- /mobile/panel >/var/log/mobile-panel.log 2>&1 &
