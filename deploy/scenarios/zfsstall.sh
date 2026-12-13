#!/bin/sh
# ZFS stall → R8. Builds a throwaway pool on a file whose writes take 400 ms
# each (loop device + device-mapper delay target), marks a "hang" the way a
# user would, and writes 32 MiB with fsync so a transaction group takes
# seconds to sync. Everything is removed at the end. Needs a host with ZFS,
# the dm-delay kernel module and sudo; fbmon (make test-up) with the zfs
# module on.
. "$(dirname "$0")/common.sh"
POOL=fbmon-zfsstall
IMG=/var/tmp/$POOL.img
DM=$POOL
loop=""
cleanup() {
	sudo zpool destroy -f "$POOL" 2>/dev/null || true
	sudo dmsetup remove "$DM" 2>/dev/null || true
	[ -n "$loop" ] && sudo losetup -d "$loop" 2>/dev/null
	sudo rm -f "$IMG"
}
trap cleanup EXIT
sudo modprobe dm-delay
sudo truncate -s 1G "$IMG"
loop=$(sudo losetup -f --show "$IMG")
sudo dmsetup create "$DM" --table "0 $(sudo blockdev --getsz "$loop") delay $loop 0 0 $loop 0 400"
sudo zpool create -O compression=off -O mountpoint="/$POOL" "$POOL" "/dev/mapper/$DM"
sleep 20 # the zfs module sees the new pool
from=$(now_ms)
curl -fsS -X POST "$FBMON_URL/api/marks" -H 'Content-Type: application/json' -d '{"note":"hang: zfs stall scenario"}' >/dev/null
log "sync write to $POOL"
sudo dd if=/dev/urandom of="/$POOL/x" bs=1M count=32 conv=fsync status=none
sleep 40 # the incident closes 30 s after its last trigger
to=$(now_ms)
report zfsstall $((from - 30000)) "$to" R8
