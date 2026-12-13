#!/bin/sh
# The provider's side goes silent for 90 s while the router answers → R14 names the line.
FBMON_URL=${FBMON_URL:-http://127.0.0.1:18090}
. "$(dirname "$0")/common.sh"
netlab_fault ispdown 90 R14 "line to the internet provider" "docker exec lab-isp /bin/sh /lab.sh cut" "docker exec lab-isp /bin/sh /lab.sh mend"
