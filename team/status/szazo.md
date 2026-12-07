# Status: szazo

- **Updated:** 2026-12-07 15:33 on k3s-1
- **Branch:** wip/szazo/m6-incidents
- **Last session note:** team/sessions/2026-12/2026-12-07-szazo-m5-network.md

## Now (claimed)

- m6-incidents: fbmon milestone M6 (incident triggers, burst mode, extra snapshots, incident detail page)

## Next

1. M6 plan (nothing coded yet): `Scheduler.Kick()` (extra cycle in every loop, quiet skip if running); `internal/core/incidents.go` detector on the bus (net.stall/net.stall_open ≥ 3 s, probe.commit_slow, probe.connect_slow, probe.fsync_slow, new fb.long_statement from fb-mon, locks.pending with a consecutive count ≥ 2, mark.keyword) → open incident, Burst(burst_minutes) + Kick, close 30 s after the last trigger, triggers JSON with count/first/last/max; `internal/store/incidents.go`; optional Snapshotter (fb-locks `-a` dump into fb_lock_dump with incident_id); fb-probe: connect+SELECT 1 vs threshold, publish timed-out steps, in-flight timer events; net-latency: second open-stall report at the incident threshold, client gaps buffered and stored only around incidents/marks (all marks published as mark.added); API /api/incidents[/{id}], incident detail page (±2 min, events API per table), incident bands on the timeline.
2. Finish M6 and pass its acceptance check (IO-throttling opens an incident automatically and closes it after recovery; the detail page shows all modules' data ±2 min).
3. net-latency client think-time events only while an incident or mark window is open (decided 2026-12-07; part of M6, SPEC §5.3).
4. M7 reports: weight await values by I/O count when aggregating (a plain mean of 2 s awaits was 14 % off iostat for bursty reads).
5. Slow-disk scenario: Docker on k3s-1 ignores `--device-write-iops` / `blkio_config`; writing the container's cgroup `io.max` works.
6. Delete the superseded wip/szazo/bootstrap branch (ask first).

## Blocked / waiting

- nothing

## Done recently

- M5 merged into main (PR #7).
- M5: net-latency (AF_PACKET on the Firebird container's veth, kernel BPF filter, flow tracking, histograms, stalls; Services API long-polls and Firebird deferred packets handled), tcp-stats (netlink in the container netns, /proc fallback), ping (connected clients). Acceptance on fb-dev: netem 500 ms moved every response to 500 ms–1 s (avg 501–503 ms, baseline 0.3–1.4 ms); a 5 s lock wait gave exactly one net_stall (4352 ms); 0 duplicate packets.
- M4 merged into main (PR #6).
- M4: docker client, fb-trace (Services API, ADR 002), fb-locks, fb-log + firebird.conf watcher. Parser tests on real fb5 trace/lock/log captures (testdata/firebird). Lock-conflict scenario (isql, no loadgen yet): pending_owners 1 for 14 s, failed UPDATE stored with its 14.9 s wait and error.
- M3 merged into main (PR #5).
