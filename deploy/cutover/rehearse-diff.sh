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
# the differences docs/ISPMGR-COMPAT.md §5 accepts, none read by the clients: live numbers
# (sizes, use, traffic: measured at another moment or counted from the switch), the previous
# panel's own table checker and page flags, an application site's PM2 fields, the cron key
# (a handle of each panel's own) and schedule type (a label for the same interval), a preset
# form's Node.js default, and the database server's
# version, which needs the agent (a rehearsal runs without one)
DEFAULT_IGNORE=user.traff_used,user.quota_used,user.letsencrypt_logs_view,userstat.usages_used,scheduler.key,scheduler.schedule_type
DEFAULT_IGNORE+=,db.size,db.version,db.id,db.item,db.has_feature,db.allow_mysqlcheck,db.mysql_check_date,db.mysql_check_status
DEFAULT_IGNORE+=,webdomain.handler,webdomain.python,webdomain.python_mode,webdomain.python_status_1
DEFAULT_IGNORE+=,preset.edit.limit_nodejs_version
ANVIS_DIFF_IGNORE=${ANVIS_DIFF_IGNORE-$DEFAULT_IGNORE}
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
