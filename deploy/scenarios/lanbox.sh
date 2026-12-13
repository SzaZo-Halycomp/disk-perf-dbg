#!/bin/sh
# A device on the local network goes silent for 90 s → R14 names that device.
FBMON_URL=${FBMON_URL:-http://127.0.0.1:18090}
. "$(dirname "$0")/common.sh"
netlab_fault lanbox 90 R14 "lanbox in the local network" "docker exec lab-lanbox /bin/sh /lab.sh cut" "docker exec lab-lanbox /bin/sh /lab.sh mend"
