#!/usr/bin/env bash
# The rehearsal's comparison with the old panel (anvis-cutover rehearse runs it with
# ANVIS_REHEARSE_HOOK=deploy/cutover/rehearse-diff.sh; ANVIS_URL, ANVIS_USER, ANVIS_PASSWORD
# and ANVIS_DB name the scratch panel):
#   - every read function, field by field (deploy/tools/shadow-diff.py; the old panel through
#     mgrctl, read-only); the differences known and accepted (docs/ISPMGR-COMPAT.md §5) are
#     listed in ANVIS_DIFF_IGNORE;
#   - the web server configuration AnvisPanel would write against the files the node runs
#     (deploy/tools/vhost-diff.py), with the agent's arguments from /etc/anvis/agent.env.
# Prints masked shapes only. Exit 0 when nothing unexpected differs.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
status=0
echo "-- /ispmgr answers, field by field"
ANVIS_AUTH="$ANVIS_USER:$ANVIS_PASSWORD" python3 deploy/tools/shadow-diff.py --forms \
  ${ANVIS_DIFF_IGNORE:+--ignore "$ANVIS_DIFF_IGNORE"} || status=1
echo "-- web server configuration"
args=$(sed -n 's/^ANVIS_AGENT_ARGS=//p' /etc/anvis/agent.env)
flags=()
read -ra words <<< "$args"; set -- "${words[@]}"
while [ $# -gt 0 ]; do
  case $1 in --default-ip|--backend-ip|--dhparam) flags+=("$1" "$2"); shift 2 ;; *) shift ;; esac
done
/usr/sbin/anvisd web-spec -db "$ANVIS_DB" | python3 deploy/tools/vhost-diff.py --agent /usr/sbin/anvis-agent "${flags[@]}" || status=1
exit $status
