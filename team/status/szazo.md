# Status: szazo

- **Updated:** 2026-12-07 17:30 on k3s-1
- **Branch:** wip/szazo/m7-reports
- **Last session note:** team/sessions/2026-12/2026-12-07-szazo-m5-network.md

## Now (claimed)

- m7-reports: fbmon milestone M7 (rule engine R1–R11, report.html, ai/summary.md/json, CSV, ZIP, Reports page, sql_detail none)

## Next

1. M7: rule engine and reports (SPEC §7), acceptance with the §12 fault scenarios.
2. M7 reports: weight await values by I/O count when aggregating (a plain mean of 2 s awaits was 14 % off iostat for bursty reads).
3. Possible M6 follow-ups: fill `incident_id` in event rows written during an incident; lock pending from fb-mon as well (SPEC names fb-mon/fb-locks, only fb-locks triggers now); the incident detail page draws all ~100 charts (a short list first may read better).
4. Delete the superseded wip/szazo/bootstrap branch (ask first).

## Blocked / waiting

- nothing

## Done recently

- M6 merged into main (PR #8).
- M6: incident detector on the bus (SPEC §4.3 triggers, burst + immediate extra cycle, fb-locks lock dump), in-flight reports from fb-probe and net-latency, think-time events only around incidents/marks, Incidents and incident detail pages, timeline bands. Acceptance: 2 write IOPS on fb-dev's cgroup (`io.max`) opened incident 1 by itself 2.3 s in (server response 22 s, statement 57 s, probe commit 8.2 s, connect 2.6 s) and closed it at the release (+30 s quiet); the detail page shows events and 107 charts ±2 min. Also fixed: ping pinged departed clients and failed whole cycles on short budgets.
- M5 merged into main (PR #7).
- M5: net-latency (AF_PACKET on the Firebird container's veth, kernel BPF filter, flow tracking, histograms, stalls; Services API long-polls and Firebird deferred packets handled), tcp-stats (netlink in the container netns, /proc fallback), ping (connected clients). Acceptance on fb-dev: netem 500 ms moved every response to 500 ms–1 s (avg 501–503 ms, baseline 0.3–1.4 ms); a 5 s lock wait gave exactly one net_stall (4352 ms); 0 duplicate packets.
- M4 merged into main (PR #6).
- M4: docker client, fb-trace (Services API, ADR 002), fb-locks, fb-log + firebird.conf watcher. Parser tests on real fb5 trace/lock/log captures (testdata/firebird). Lock-conflict scenario (isql, no loadgen yet): pending_owners 1 for 14 s, failed UPDATE stored with its 14.9 s wait and error.
- M3 merged into main (PR #5).
