# m8-platform: 2026-12-13

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Status file:** team/status/szazo.md

## Goal

Get the test env running again, live-test fbmon against a copy onto the new 5-disk
raidz2 `backuppool`, add ZFS/network checks, group the timeline, and watch disks by
stable ID instead of sdX. All of it goes into PR #10.

## Done

- Test env was down after the 2026-12-12 reboot (`/dev/sdc` missing at container start). Fixed for good by ADR 005 (no per-disk `devices:`).
- Fix: truenas-jobs closed no jobs that dropped out of the newest 200, so R9 blamed a 5-day-old scrub (`internal/modules/truenasjobs/`, `ts_seen` column, state GONE).
- ZFS pool health via `zpool status -j` + `/dev/zfs` (ADR 004, `internal/modules/zfs/health.go`); write throttle `zfs.tx_*`; `nic.*` link use (`internal/modules/host/nic.go`).
- Rules R12 Pool health and R13 Link saturated, R8 throttle evidence, pool device table, report lists only pools/disks seen in the range (`internal/report/`).
- Timeline in collapsible sections, grouped picker, top 5 + "others" per chart (`web/js/timeline.js`).
- Disks by stable ID (ADR 005): `internal/hostdisk/`, `internal/core/diskwatch.go`, `disks.watch` in fbmon.yaml, `GET/PUT /api/disks`, Disks page `web/js/disks.js`; disks/smart/zfs use `disk=<name>`; `disk_id` dropped from report ZIPs.
- Live (report #17): R13 eno1 99 % receiving (the 1 Gbit link limits the copy), R12 checksum errors sdd 2 / sde 1 / sdf 1, scrub repaired 176 KiB. Write throttle 0.
- PR #10 description updated; CI green; `make test`, `make lint`, `make compose-check` green.

## Decisions

- [ADR 004](../../docs/decisions/004-zpool-status-for-pool-health.md): image ships `zpool`; `/dev/zfs` (rw, only `zpool status`).
- [ADR 005](../../docs/decisions/005-disks-by-stable-id.md): disks by by-id ID (ata-/nvme- first; `usb-` names are shared by enclosure bays and never match); container mounts `/dev:/host/dev:ro` + `--device-cgroup-rule 'b *:* r'`.

## Open questions

- k3s-1 `sdc` (8 TB, USB port 2-4.2) lost its `/dev/disk/by-id` links but is still ONLINE and writing in backuppool; fbmon names it `dev-sdc`. Did szazo mean to remove it?
- `team/sessions/README.md` links ADR 006 (session notes), which is not in `docs/decisions/`: number 006 may clash with the next project ADR.
- Disks page and the new timeline were not yet looked at in a browser.

## Next steps

1. Open <http://192.168.201.81:18080/#disks> and #timeline on k3s-1 (`make test-up` if down) and check the pages look right.
2. On k3s-1: `sudo udevadm trigger --subsystem-match=block`; then on the Disks page tick sdc's real ID, untick `dev-sdc`, save. Or, if sdc is to go, check `zpool status backuppool` first.
3. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
4. Merge PR #10 (szazo).
5. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`), now with `truenas-full.yml`'s `/dev:/host/dev:ro`, `device_cgroup_rules`, `/dev/zfs`; check the `b *:* r` rule and `smartctl -d sat` work there (SPEC §13).
6. Later: M7 await weighting; M6 follow-ups; delete old remote wip branches (ask first); M9.

## Files touched

`internal/{core,hostdisk,web,report}/`, `internal/modules/{host,zfs,disks,smart,truenasjobs}/`, `web/`, `cmd/fbmon/main.go`, `deploy/{Dockerfile,fbmon.example.yaml,examples/truenas-full.yml}`, `Makefile`, `docs/{SPEC.md,INDEX.md,decisions/004-*,decisions/005-*}`, `testdata/`, `CHANGELOG.md`, `team/status/szazo.md`
