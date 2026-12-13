#!/bin/sh
# The router goes silent for 60 s (a restart) → R14 names the router, restart likely.
FBMON_URL=${FBMON_URL:-http://127.0.0.1:18090}
. "$(dirname "$0")/common.sh"
netlab_fault routerdown 60 R14 "restart or power loss" "docker exec lab-router /bin/sh /lab.sh cut" "docker exec lab-router /bin/sh /lab.sh mend"
