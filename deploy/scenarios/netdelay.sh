#!/bin/sh
# Network delay and loss to one client → R5. A client container queries every
# second over one connection; its veth gets netem 500 ms delay, 2 % loss for
# 3 minutes.
. "$(dirname "$0")/common.sh"
docker rm -f fbmon-netclient >/dev/null 2>&1 || true
docker run -d --name fbmon-netclient --network "$FB_NET" -e ISC_PASSWORD="$FB_PASSWORD" "$FB_IMAGE" \
	sh -c "while true; do echo 'SELECT COUNT(*) FROM RDB\$DATABASE;'; sleep 1; done | /opt/firebird/bin/isql -q -u SYSDBA $FB_DB >/dev/null 2>&1" >/dev/null
trap 'docker rm -f fbmon-netclient >/dev/null 2>&1' EXIT
sleep 60
idx=$(docker exec fbmon-netclient cat /sys/class/net/eth0/iflink)
dev=$(ip -o link | awk -F': ' -v i="$idx" '$1 == i {print $2}' | cut -d@ -f1)
from=$(now_ms)
log "netem on $dev"
sudo tc qdisc add dev "$dev" root netem delay 500ms loss 2%
sleep 180
sudo tc qdisc del dev "$dev" root
to=$(now_ms)
sleep 30
report netdelay $((from - 30000)) $((to + 30000)) R5
