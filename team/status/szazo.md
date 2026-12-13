# Status: szazo

- **Updated:** 2026-12-13 15:05 on k3s-1
- **Branch:** wip/szazo/timeline-all
- **Last session note:** team/sessions/2026-12/2026-12-13-szazo-m8-platform.md

## Now (claimed)

- timeline-all: Timeline drew nothing with more than 50 charts ticked (API 50-name limit); fixed with chunked queries

## Next

1. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
2. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`) with the new `truenas-full.yml` (`/dev:/host/dev:ro`, `device_cgroup_rules`, `/dev/zfs`); check `b *:* r` and `smartctl -d sat` there (SPEC §13).
3. Later: M7 await weighting; M6 follow-ups; M9.

## Blocked / waiting

- Step 2 needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-13: PR #10 merged (b813c28), branch deleted.
- 2026-12-13: k3s-1 sdc's by-id links restored (`udevadm trigger`); now watched as `ata-…_ZA19YNN0`, `dev-sdc` dropped.
- 2026-12-13: Disks page and timeline checked in headless Chrome; timeline now two columns on wide screens, empty series (gone pools) hidden, disk names fit.
- 2026-12-13 (PR #10): disks by stable by-id ID (ADR 005): `disks.watch` in fbmon.yaml (first start saved all 7), Disks page, `disk=<name>` labels follow a disk across sdX changes, container reads host /dev ro with `b *:* r`. `usb-` IDs are shared by enclosure bays, never matched. k3s-1 sdc lost its by-id links but still writes in backuppool (`dev-sdc`).
- 2026-12-13 (PR #10): truenas-jobs closes jobs that drop out of the newest list (R9 blamed a 5-day-old scrub); zfs pool health (ADR 004), write throttle, `nic.*`; rules R12, R13; timeline in sections. Live: R13 eno1 99 %, R12 checksum errors on sdd/sde/sdf.
