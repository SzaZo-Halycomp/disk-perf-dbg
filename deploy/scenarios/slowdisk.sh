#!/bin/sh
# Slow disk → R1. Limits fb-dev's writes to 2 IOPS for 60 s under load through
# the container's cgroup io.max (Docker's --device-write-iops is ignored on
# some hosts). DEV is the major:minor of the disk under the database (default:
# the whole disk of the data directory's file system).
. "$(dirname "$0")/common.sh"
id=$(docker inspect -f '{{.Id}}' "$FB_CONTAINER")
cg=/sys/fs/cgroup/system.slice/docker-$id.scope/io.max
if [ -z "${DEV:-}" ]; then
	src=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/var/lib/firebird/data"}}{{.Source}}{{end}}{{end}}' "$FB_CONTAINER")
	part=$(findmnt -no SOURCE -T "$src")
	disk=$(lsblk -no PKNAME "$part" | head -1)
	DEV=$(lsblk -dno MAJ:MIN "/dev/${disk:-${part#/dev/}}" | tr -d ' ')
fi
load 160 &
sleep 40
from=$(now_ms)
log "throttle $DEV wiops=2"
echo "$DEV wiops=2" | sudo tee "$cg" >/dev/null
trap 'echo "$DEV wiops=max" | sudo tee "$cg" >/dev/null' EXIT
sleep 60
echo "$DEV wiops=max" | sudo tee "$cg" >/dev/null
trap - EXIT
to=$(now_ms)
wait
sleep 40 # the incident closes 30 s after its last trigger
report slowdisk $((from - 30000)) $((to + 30000)) R1
