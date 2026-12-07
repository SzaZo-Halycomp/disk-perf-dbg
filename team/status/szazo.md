# Status: szazo

- **Updated:** 2026-12-07 13:05 on k3s-1
- **Branch:** wip/szazo/m2-host-storage
- **Last session note:** none

## Now (claimed)

- m2-host-storage: fbmon milestone M2 (modules host incl. PSI, disks incl. flush stats, fsync-probe)

## Next

1. Get M2 reviewed (PR from wip/szazo/m2-host-storage), then start M3 (Firebird polling).
2. M7 reports: weight await values by I/O count when aggregating (a plain mean of 2 s awaits was 14 % off iostat for bursty reads).
3. Slow-disk scenario (M6/M7): Docker 26 on k3s-1 ignores `--device-write-iops` / `blkio_config`; writing the container's cgroup `io.max` works.
4. Delete the superseded wip/szazo/bootstrap branch (ask first).

## Blocked / waiting

- nothing

## Done recently

- M2: host, disks, fsync-probe. Within 10 % of iostat -x and PSI totals; fsync 3 ms → 518 ms under io.max wiops=2.
- M1 merged into main (PR #3).
- M1 core UI: acceptance check passes (demo sine on the timeline, marks as lines; checked in headless Chrome).
- M0 merged into main (PR #2).
- M0 skeleton: all acceptance checks pass (health OK, 7.5 MiB RAM, compose examples valid).
- Bootstrap PR #1 merged into main (2026-12-07).
- Committed the team-workflow scaffold (0c456f3).
- Filled in AGENTS.md placeholders; listed docs/SPEC.md in docs/INDEX.md.
