# Status: szazo

- **Updated:** 2026-12-13 17:25 on k3s-1
- **Branch:** wip/szazo/m10-network-page
- **Last session note:** team/sessions/2026-12/2026-12-13-szazo-m8-platform.md

## Now (claimed)

- m10-network-page: M10 step 1 (ADR 007): ping targets with layers, Network page, discovery

## Next

1. M10 step 2: `net_outage` events and the incident trigger (SPEC §5.3, §4.3).
2. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
3. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`) with the new `truenas-full.yml` (`/dev:/host/dev:ro`, `device_cgroup_rules`, `/dev/zfs`); check `b *:* r` and `smartctl -d sat` there (SPEC §13).
4. Later: M7 await weighting; M6 follow-ups; M9.

## Blocked / waiting

- Step 3 needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-13: M10 step 1: Network page, live ping target list with layers, discovery (route, neighbours, traceroute ISP hop: 145.236.238.214 from k3s-1). PR #12 (ADR 007) merged.
- 2026-12-13: PR #11 merged (8dcf176): timeline drew nothing with > 50 charts ticked (API 50-name limit).
- 2026-12-13: PR #10 merged (b813c28), branch deleted.
- 2026-12-13: k3s-1 sdc's by-id links restored (`udevadm trigger`); now watched as `ata-…_ZA19YNN0`, `dev-sdc` dropped.
- 2026-12-13: Disks page and timeline checked in headless Chrome; timeline now two columns on wide screens, empty series (gone pools) hidden, disk names fit.
