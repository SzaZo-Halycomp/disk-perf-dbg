# 004: zpool status for pool health

- **Status:** Accepted
- **Date:** 2026-12-13
- **Author:** szazo

## Context

The zfs module reads only kstats (`/proc/spl/kstat/zfs`): ARC, txgs, pool state.
Per-device read/write/checksum errors, slow I/Os and the last scrub's result are not
in any kstat. A live test on k3s-1 (5-disk raidz2 `backuppool`) showed why that
matters: three disks had checksum errors and the scrub had repaired 176K, and fbmon
said nothing. SPEC §5.2 said "the image has no ZFS tools".

Options: the TrueNAS API (`pool.query` topology) works only on TrueNAS; talking to
`/dev/zfs` with our own ioctl code means rebuilding nvlist handling; the `zpool`
binary prints all of it as JSON (`zpool status -j`, OpenZFS 2.3+).

## Decision

- The image installs Alpine's `zfs` package. The zfs module runs
  `zpool status -j --json-int -p` at most once a minute, with a 15 s timeout.
- It needs `/dev/zfs` in the container. libzfs opens it read-write, so the device
  is mapped without `:r`. fbmon runs no other zpool or zfs command (SPEC §10).
- Without the binary or the device, pool health is off and the rest of the module
  works as before (logged once at start). `modules.zfs.pool_health: false` turns it off.
- The "hostid mismatch" status (ZFS-8000-EY) is ignored: a container has no
  `/etc/hostid`, so zpool always reports it there.
- Tested: Alpine zfs 2.4.5 userland against a 2.3.9 kernel module reads status fine.

## Consequences

- The image grows by the zfs userland (a few MB).
- Rule R12 (pool health) can name failing disks; the report's NAS section lists
  errors per device and the last scrub.
- A much newer userland than the host's kernel module might one day misread the
  JSON; the parser ignores fields it does not know, and errors are logged once.
