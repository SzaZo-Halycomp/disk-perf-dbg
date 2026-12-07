# m5-network: 2026-12-07

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m5-network
- **Status file:** team/status/szazo.md

## Goal

Build fbmon milestones M4 and M5 (docs/CLAUDE.md) and pass their acceptance checks.

## Done

- M4 (Firebird via Docker) merged into main as PR #6: `internal/docker`, fb-trace, fb-locks,
  fb-log, firebird.conf watcher (ADR 002: trace over the Services API).
- M5 network modules, PR #7 open (CI green), commit 99dd0ff:
  - `internal/modules/netlatency/`: AF_PACKET capture (`github.com/gopacket/gopacket` fork,
    CGO-free), kernel BPF filter (headers only), flow tracker, `net_hist_1m`, `net_stall`.
  - `internal/modules/tcpstats/`: SOCK_DIAG + TCP_INFO in the Firebird container netns,
    `/proc/<pid>/net/tcp` fallback, `tcp_conn`.
  - `internal/modules/ping/`: configured targets + clients from `clients.seen` bus events
    (tcp-stats and fb-mon publish them).
  - `internal/hostnet/`: netns path, veth peer lookup.
  - `make test-net`: live network tests in a privileged container. `make test-up` now runs on the
    host network with NET_RAW, NET_ADMIN, SYS_ADMIN and `pid: host`.
- Acceptance on fb-dev (isql containers as clients, no loadgen yet): netem 500 ms moved every
  response to the 500 ms–1 s bucket (avg 501–503 ms vs 0.3–1.4 ms); a 5 s lock wait gave exactly
  one `net_stall` (4352 ms); 0 duplicate packets.

## Decisions

- fb-trace's own Services API connection (1 s long-poll) is detected by behaviour and not
  measured (user's choice; SPEC §5.3).
- `interface: auto` captures on the Firebird container's veth: the bridge device does not see
  container-to-container traffic. Fallback: the bridge.
- Firebird deferred packets (≤ 16 bytes, unanswered) are not requests: never reported open,
  timing restarts on the client's next data after 200 ms (SPEC §5.3).
- ADRs: [ADR 002](../../../docs/decisions/002-trace-over-services-api.md) (M4).

## Open questions

- Client think-time events fire for every idle gap > 5 s (fbmon's own pool every 10 s).
  Proposal: keep them only around incidents and marks (M6). Waiting for the user.

## Next steps

1. Check PR #7 (`gh pr view 7`); merge it into main when the user says so, then start M6
   (incidents; docs/CLAUDE.md) on a new `wip/szazo/m6-incidents` branch.
2. Ask the user about the client think-time events (open question above) before or during M6.
3. M7: weight disk await values by I/O count when aggregating.
4. Slow-disk scenario: Docker on k3s-1 ignores blkio limits; write the container cgroup `io.max`
   with sudo instead.
5. Delete the superseded `wip/szazo/bootstrap` branch (ask first).

## Files touched

`internal/modules/{netlatency,tcpstats,ping}/`, `internal/hostnet/`, `internal/docker/`,
`internal/core/config.go`, `internal/core/defaults.yaml`, `internal/modules/{modules.go,fbmon/fbmon.go}`,
`docs/SPEC.md`, `docs/CLAUDE.md`, `AGENTS.md`, `CHANGELOG.md`, `Makefile`, `deploy/*.yaml`,
`deploy/examples/truenas-full.fbmon.yaml`, `testdata/firebird/`, `web/js/timeline.js`.
