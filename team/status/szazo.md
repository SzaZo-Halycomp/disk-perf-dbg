# Status: szazo

- **Updated:** 2026-12-13 13:40 on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Last session note:** team/sessions/2026-12/2026-12-13-szazo-m8-platform.md

## Now (claimed)

- m8-platform (PR #10): fbmon milestone M8 (platform modules cgroup, zfs, smart, truenas-jobs; rules R6 cgroup, R8, R9, R11, R12, R13), ZFS pool health (ADR 004), disks by stable ID + Disks page (ADR 005), timeline sections

## Next

1. On k3s-1: `sudo udevadm trigger --subsystem-match=block`; then on the Disks page tick sdc's real ID, untick `dev-sdc`, save. Or, if sdc is to go, check `zpool status backuppool` first.
2. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
3. Merge PR #10 (szazo).
4. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`) with the new `truenas-full.yml` (`/dev:/host/dev:ro`, `device_cgroup_rules`, `/dev/zfs`); check `b *:* r` and `smartctl -d sat` there (SPEC §13).
5. Later: M7 await weighting; M6 follow-ups; delete old remote wip branches (ask first); M9.

## Blocked / waiting

- Step 5 needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-13: Disks page and timeline checked in headless Chrome; timeline now two columns on wide screens, empty series (gone pools) hidden, disk names fit.
- 2026-12-13 (PR #10): disks by stable by-id ID (ADR 005): `disks.watch` in fbmon.yaml (first start saved all 7), Disks page, `disk=<name>` labels follow a disk across sdX changes, container reads host /dev ro with `b *:* r`. `usb-` IDs are shared by enclosure bays, never matched. k3s-1 sdc lost its by-id links but still writes in backuppool (`dev-sdc`).
- 2026-12-13 (PR #10): truenas-jobs closes jobs that drop out of the newest list (R9 blamed a 5-day-old scrub); zfs pool health (ADR 004), write throttle, `nic.*`; rules R12, R13; timeline in sections. Live: R13 eno1 99 %, R12 checksum errors on sdd/sde/sdf.
- 2026-12-12: TrueNAS deployment steps for M8 acceptance worked out; no code changes.
- M8 live: truenas-jobs against the real TrueNAS; R9 scrub check top at 60 %; R4 poller fix (`TestR4PollerCutShort`).
- M8: PR #10 open: modules cgroup, zfs, smart, truenas-jobs; rules R8, R9, R6 cgroup, R11; `make scenario S=zfsstall` → R8 85 %.
