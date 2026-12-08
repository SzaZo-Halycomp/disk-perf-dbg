# Status: szazo

- **Updated:** 2026-12-08 16:29 on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Last session note:** team/sessions/2026-12/2026-12-08-szazo-m8-platform-2.md

## Now (claimed)

- m8-platform: fbmon milestone M8 (platform modules cgroup, zfs, smart, truenas-jobs; rules R8, R9, R11 SMR/load cycles, R6 cgroup throttling)

## Next

1. Review and merge PR #10 (CI green, nothing left to push). szazo merges it.
2. M8 acceptance on TrueNAS (SPEC §11.1) with Firebird on a TrueNAS pool: txg times, SMART of all disks, Firebird container pressure; R9 with a scrub on the database's pool (expect R9 top at 75 %).
3. M7 reports: weight await values by I/O count when aggregating (a plain mean of 2 s awaits was 14 % off iostat for bursty reads).
4. Possible M6 follow-ups: fill `incident_id` in event rows written during an incident; lock pending from fb-mon as well; the incident detail page draws all ~100 charts (a short list first may read better).
5. Delete the superseded wip/szazo/bootstrap branch (ask first).
6. Then M9 (docs/CLAUDE.md).

## Blocked / waiting

- nothing

## Done recently

- M8 live: truenas-jobs against the real TrueNAS (dev network pinned to 172.30.0.0/24; local `tls_verify: false`); R9 scrub check top at 60 %. Fixed R4 firing on fbmon's own poller when a mark cut its pause short (`TestR4PollerCutShort`). Pushed to PR #10, CI green, description updated.
- M8: PR #10 open. modules cgroup, zfs, smart, truenas-jobs with fixtures from this host (SMART serials scrubbed); rules R8, R9, R6 cgroup, R11 SMR/load cycles; report NAS section and CSVs. Live on k3s-1: SMART of sda/sdb read, sdc–sdg left in standby; cgroup series for every container incl. fb-dev; `make scenario S=zfsstall` (pool behind 400 ms dm-delay) → R8 85 % with a 63 s txg, recorded as `r8_zfs_stall`. Fixed on the way: R4 blamed fbmon's own 10 s polling connection; a recreated pool's txgs were skipped; R8 missed txgs that finished after the window.
- M7 merged into main (PR #9).
- M7: rule engine R1–R11 in `internal/report` (ADR 003: central rules), report.html + ai/summary.md/json + CSV + ZIP with `sql_detail: none`, Reports page, verdicts on the incident page, `make scenario`. Acceptance: slow disk → R1 95 %, netem → R5 95 %, lock wait → R2 90 % (names the holder from the conflict error), missing index → R3 85 %, long transaction → R7 55 %; six recorded runs replay in `TestRecordedScenarios`. Privacy grep of a real ZIP: no SQL text, literals or plans. Fixed on the way: R5 fired on ping loss of departed/short-lived clients; R2/R7 named the garbage collector's transaction.
- M6 merged into main (PR #8).
