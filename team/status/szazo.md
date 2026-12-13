# Status: szazo

- **Updated:** 2026-12-13 16:10 on k3s-1
- **Branch:** wip/szazo/network-watch
- **Last session note:** team/sessions/2026-12/2026-12-13-szazo-m8-platform.md

## Now (claimed)

- network-watch: ADR 007 + SPEC §5.6 (proposed): fbmon's second use, finding where a home/office network breaks; then M10

## Next

1. szazo to review and accept ADR 007 (status Proposed), then M10 step 1: ping targets with layers + Network page.
2. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
3. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`) with the new `truenas-full.yml` (`/dev:/host/dev:ro`, `device_cgroup_rules`, `/dev/zfs`); check `b *:* r` and `smartctl -d sat` there (SPEC §13).
4. Later: M7 await weighting; M6 follow-ups; M9.

## Blocked / waiting

- Step 3 needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-13: PR #11 merged (8dcf176): timeline drew nothing with > 50 charts ticked (API 50-name limit).
- 2026-12-13: PR #10 merged (b813c28), branch deleted.
- 2026-12-13: k3s-1 sdc's by-id links restored (`udevadm trigger`); now watched as `ata-…_ZA19YNN0`, `dev-sdc` dropped.
- 2026-12-13: Disks page and timeline checked in headless Chrome; timeline now two columns on wide screens, empty series (gone pools) hidden, disk names fit.
- 2026-12-13 (PR #10): disks by stable by-id ID (ADR 005): `disks.watch` in fbmon.yaml (first start saved all 7), Disks page, `disk=<name>` labels follow a disk across sdX changes, container reads host /dev ro with `b *:* r`. `usb-` IDs are shared by enclosure bays, never matched. k3s-1 sdc lost its by-id links but still writes in backuppool (`dev-sdc`).
