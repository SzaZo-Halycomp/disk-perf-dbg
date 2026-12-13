#!/bin/sh
# The internet's DNS server stops for 90 s, addresses still answer → R14 names DNS.
FBMON_URL=${FBMON_URL:-http://127.0.0.1:18090}
. "$(dirname "$0")/common.sh"
netlab_fault dnsdown 90 R14 "DNS failed" "docker exec lab-internet pkill dnsmasq" "docker exec -d lab-internet /bin/sh /lab.sh dns"
