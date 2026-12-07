# Status: szazo

- **Updated:** 2026-12-07 14:46 on k3s-1
- **Branch:** wip/szazo/m5-network
- **Last session note:** none

## Now (claimed)

- m5-network: fbmon milestone M5 (net-latency, tcp-stats, ping)

## Next

1. Get M5 reviewed (PR from wip/szazo/m5-network).
2. M7 reports: weight await values by I/O count when aggregating (a plain mean of 2 s awaits was 14 % off iostat for bursty reads).
3. Slow-disk scenario (M6/M7): Docker 26 on k3s-1 ignores `--device-write-iops` / `blkio_config`; writing the container's cgroup `io.max` works.
4. Decide whether net-latency client think-time events should only be kept around incidents/marks (every idle gap over 5 s is an event now).
5. Delete the superseded wip/szazo/bootstrap branch (ask first).

## Blocked / waiting

- nothing

## Done recently

- M5: net-latency (AF_PACKET on the Firebird container's veth, kernel BPF filter, flow tracking, histograms, stalls; Services API long-polls and Firebird deferred packets handled), tcp-stats (netlink in the container netns, /proc fallback), ping (connected clients). Acceptance on fb-dev: netem 500 ms moved every response to 500 ms–1 s (avg 501–503 ms, baseline 0.3–1.4 ms); a 5 s lock wait gave exactly one net_stall (4352 ms); 0 duplicate packets.
- M4 merged into main (PR #6).
- M4: docker client, fb-trace (Services API, ADR 002), fb-locks, fb-log + firebird.conf watcher. Parser tests on real fb5 trace/lock/log captures (testdata/firebird). Lock-conflict scenario (isql, no loadgen yet): pending_owners 1 for 14 s, failed UPDATE stored with its 14.9 s wait and error.
- M3 merged into main (PR #5).
- M3: fb-header, fb-mon, fb-probe, Settings connection test. Live tests against firebird:5 pass (Srp256, ChaCha64 wire crypt). Under io.max wiops=2: tps 34 → 0.3, writes/s 160 → 0, gap grows with a held snapshot; the probe timed out at the 2 s budget, so it now has its own 30 s limit and keeps the elapsed time.
- M2 merged into main (PR #4).
- M2: host, disks, fsync-probe. Within 10 % of iostat -x and PSI totals; fsync 3 ms → 518 ms under io.max wiops=2.
- M1 merged into main (PR #3).
- M1 core UI: acceptance check passes (demo sine on the timeline, marks as lines; checked in headless Chrome).
- M0 merged into main (PR #2).
- M0 skeleton: all acceptance checks pass (health OK, 7.5 MiB RAM, compose examples valid).
- Bootstrap PR #1 merged into main (2026-12-07).
- Committed the team-workflow scaffold (0c456f3).
- Filled in AGENTS.md placeholders; listed docs/SPEC.md in docs/INDEX.md.
