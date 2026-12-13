# Status: szazo

- **Updated:** 2026-12-13 13:21 on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Last session note:** team/sessions/2026-12/2026-12-12-szazo-m8-platform.md

## Now (claimed)

- m8-platform: fbmon milestone M8 (platform modules cgroup, zfs, smart, truenas-jobs; rules R8, R9, R11 SMR/load cycles, R6 cgroup throttling)
- m8-platform (into PR #10): truenas-jobs stale RUNNING job fix; zfs pool health/errors, NIC throughput vs link speed, ZFS write throttle; timeline grouped by section; disks by stable ID + Disks page (ADR 005)

## Next

1. Merge PR #10 (szazo).
2. M8 acceptance on TrueNAS (SPEC §11.1): build and load the image, write the config, install `truenas-full.yml` as a Custom App. Step-by-step list in the last session note.
3. Check: all modules available, txg times per pool, SMART of all disks, Firebird container pressure, TrueNAS jobs.
4. R9 with Firebird on the scrubbed pool (expect R9 top at 75 %); write the SPEC §13 answers; tick the PR #10 test-plan box.
5. Later: M7 await weighting; M6 follow-ups; delete wip/szazo/bootstrap (ask first); M9.

## Blocked / waiting

- Step 2 needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-13 (PR #10): disks by stable by-id ID (ADR 005): `disks.watch` saved in fbmon.yaml (first start saves all), Disks page, metrics `disk=<name>` follow a disk across sdX changes, container reads host /dev ro with `b *:* r` (no per-disk devices). Live: 6 disks saved; sdc lost its udev by-id links but still writes in backuppool (fbmon calls it `dev-sdc`); usb- IDs are shared by enclosure bays, never matched.
- 2026-12-13 (PR #10): truenas-jobs closes jobs that drop out of the newest list (R9 blamed a 5-day-old scrub); zfs pool health via `zpool status -j` + `/dev/zfs` (ADR 004), write throttle, `nic.*` link use; rules R12 Pool health, R13 Link saturated; report lists only pools seen in the range; timeline in sections. Live on k3s-1 during a copy to backuppool: R13 eno1 99 % receiving, R12 checksum errors on sdd/sde/sdf.
- TrueNAS deployment steps for M8 acceptance worked out (2026-12-12 note); no code changes.
- M8 live: truenas-jobs against the real TrueNAS (dev network pinned to 172.30.0.0/24; local `tls_verify: false`); R9 scrub check top at 60 %. Fixed R4 firing on fbmon's own poller when a mark cut its pause short (`TestR4PollerCutShort`). Pushed to PR #10, CI green, description updated.
- M8: PR #10 open. modules cgroup, zfs, smart, truenas-jobs with fixtures from this host (SMART serials scrubbed); rules R8, R9, R6 cgroup, R11 SMR/load cycles; report NAS section and CSVs. Live on k3s-1: SMART of sda/sdb read, sdc–sdg left in standby; cgroup series for every container incl. fb-dev; `make scenario S=zfsstall` (pool behind 400 ms dm-delay) → R8 85 % with a 63 s txg, recorded as `r8_zfs_stall`. Fixed on the way: R4 blamed fbmon's own 10 s polling connection; a recreated pool's txgs were skipped; R8 missed txgs that finished after the window.
- M7 merged into main (PR #9).
- M7: rule engine R1–R11 in `internal/report` (ADR 003: central rules), report.html + ai/summary.md/json + CSV + ZIP with `sql_detail: none`, Reports page, verdicts on the incident page, `make scenario`. Acceptance: slow disk → R1 95 %, netem → R5 95 %, lock wait → R2 90 % (names the holder from the conflict error), missing index → R3 85 %, long transaction → R7 55 %; six recorded runs replay in `TestRecordedScenarios`. Privacy grep of a real ZIP: no SQL text, literals or plans. Fixed on the way: R5 fired on ping loss of departed/short-lived clients; R2/R7 named the garbage collector's transaction.
