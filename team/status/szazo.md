# Status: szazo

- **Updated:** 2026-12-07 15:23 on k3s-1
- **Branch:** wip/szazo/m5-network
- **Last session note:** team/sessions/2026-12/2026-12-07-szazo-m5-network.md

## Now (claimed)

- m5-network: fbmon milestone M5 (net-latency, tcp-stats, ping)

## Next

1. Check PR #7 (`gh pr view 7`); merge it into main when the user says so, then start M6 (incidents) on `wip/szazo/m6-incidents`.
2. Ask the user whether net-latency client think-time events should only be kept around incidents/marks (every idle gap over 5 s is an event now).
3. M7 reports: weight await values by I/O count when aggregating (a plain mean of 2 s awaits was 14 % off iostat for bursty reads).
4. Slow-disk scenario (M6/M7): Docker on k3s-1 ignores `--device-write-iops` / `blkio_config`; writing the container's cgroup `io.max` works.
5. Delete the superseded wip/szazo/bootstrap branch (ask first).

## Blocked / waiting

- nothing

## Done recently

- M5 PR #7 opened (CI green).
- M5: net-latency (AF_PACKET on the Firebird container's veth, kernel BPF filter, flow tracking, histograms, stalls; Services API long-polls and Firebird deferred packets handled), tcp-stats (netlink in the container netns, /proc fallback), ping (connected clients). Acceptance on fb-dev: netem 500 ms moved every response to 500 ms–1 s (avg 501–503 ms, baseline 0.3–1.4 ms); a 5 s lock wait gave exactly one net_stall (4352 ms); 0 duplicate packets.
- M4 merged into main (PR #6).
- M4: docker client, fb-trace (Services API, ADR 002), fb-locks, fb-log + firebird.conf watcher. Parser tests on real fb5 trace/lock/log captures (testdata/firebird). Lock-conflict scenario (isql, no loadgen yet): pending_owners 1 for 14 s, failed UPDATE stored with its 14.9 s wait and error.
- M3 merged into main (PR #5).
