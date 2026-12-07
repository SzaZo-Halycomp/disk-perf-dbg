# Status: szazo

- **Updated:** 2026-12-07 21:40 on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Last session note:** team/sessions/2026-12/2026-12-07-szazo-m5-network.md

## Now (claimed)

- m8-platform: fbmon milestone M8 (platform modules cgroup, zfs, smart, truenas-jobs; rules R8, R9, R11 SMR/load cycles, R6 cgroup throttling)

## Next

1. M8 open: truenas-jobs live test against a real TrueNAS (needs `deploy/dev/truenas.env` with TRUENAS_URL and TRUENAS_API_KEY), R9 scrub scenario there; acceptance on TrueNAS (SPEC §11.1): txg times, SMART of all disks, Firebird container pressure.
2. M7 reports: weight await values by I/O count when aggregating (a plain mean of 2 s awaits was 14 % off iostat for bursty reads).
3. Possible M6 follow-ups: fill `incident_id` in event rows written during an incident; lock pending from fb-mon as well (SPEC names fb-mon/fb-locks, only fb-locks triggers now); the incident detail page draws all ~100 charts (a short list first may read better).
4. Delete the superseded wip/szazo/bootstrap branch (ask first).

## Blocked / waiting

- nothing

## Done recently

- M8 (local, not pushed): modules cgroup, zfs, smart, truenas-jobs with fixtures from this host (SMART serials scrubbed); rules R8, R9, R6 cgroup, R11 SMR/load cycles; report NAS section and CSVs. Live on k3s-1: SMART of sda/sdb read, sdc–sdg left in standby; cgroup series for every container incl. fb-dev; `make scenario S=zfsstall` (pool behind 400 ms dm-delay) → R8 85 % with a 63 s txg, recorded as `r8_zfs_stall`. Fixed on the way: R4 blamed fbmon's own 10 s polling connection; a recreated pool's txgs were skipped; R8 missed txgs that finished after the window.

- M7 merged into main (PR #9).
- M7: rule engine R1–R11 in `internal/report` (ADR 003: central rules), report.html + ai/summary.md/json + CSV + ZIP with `sql_detail: none`, Reports page, verdicts on the incident page, `make scenario`. Acceptance: slow disk → R1 95 %, netem → R5 95 %, lock wait → R2 90 % (names the holder from the conflict error), missing index → R3 85 %, long transaction → R7 55 %; six recorded runs replay in `TestRecordedScenarios`. Privacy grep of a real ZIP: no SQL text, literals or plans. Fixed on the way: R5 fired on ping loss of departed/short-lived clients; R2/R7 named the garbage collector's transaction.
- M6 merged into main (PR #8).
- M6: incident detector on the bus (SPEC §4.3 triggers, burst + immediate extra cycle, fb-locks lock dump), in-flight reports from fb-probe and net-latency, think-time events only around incidents/marks, Incidents and incident detail pages, timeline bands. Acceptance: 2 write IOPS on fb-dev's cgroup (`io.max`) opened incident 1 by itself 2.3 s in (server response 22 s, statement 57 s, probe commit 8.2 s, connect 2.6 s) and closed it at the release (+30 s quiet); the detail page shows events and 107 charts ±2 min. Also fixed: ping pinged departed clients and failed whole cycles on short budgets.
- M5 merged into main (PR #7).
- M5: net-latency (AF_PACKET on the Firebird container's veth, kernel BPF filter, flow tracking, histograms, stalls; Services API long-polls and Firebird deferred packets handled), tcp-stats (netlink in the container netns, /proc fallback), ping (connected clients). Acceptance on fb-dev: netem 500 ms moved every response to 500 ms–1 s (avg 501–503 ms, baseline 0.3–1.4 ms); a 5 s lock wait gave exactly one net_stall (4352 ms); 0 duplicate packets.
- M4 merged into main (PR #6).
- M4: docker client, fb-trace (Services API, ADR 002), fb-locks, fb-log + firebird.conf watcher. Parser tests on real fb5 trace/lock/log captures (testdata/firebird). Lock-conflict scenario (isql, no loadgen yet): pending_owners 1 for 14 s, failed UPDATE stored with its 14.9 s wait and error.
- M3 merged into main (PR #5).
