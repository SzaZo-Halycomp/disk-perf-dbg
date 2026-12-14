# CLAUDE.md — build instructions for fbmon

Read `SPEC.md` first. It is the source of truth. If something in the spec turns out
to be impossible or wrong, stop, explain why, and propose a change before coding
around it.

## Project rules

- Language: Go (latest stable). Module path: `fbmon`.
- **CGO-free** wherever possible (`CGO_ENABLED=0`). If a dependency needs CGO,
  ask first.
- Dependencies (preferred): `modernc.org/sqlite`, `github.com/nakagami/firebirdsql`,
  `github.com/gopacket/gopacket` (afpacket; the maintained fork; `google/gopacket`'s
  afpacket needs CGO), `github.com/vishvananda/netlink`,
  `github.com/vishvananda/netns`, `github.com/prometheus-community/pro-bing`,
  `gopkg.in/yaml.v3`. Docker: use a **minimal own client over the unix socket**
  (list, inspect, exec create/start/attach stream) instead of the full Docker SDK.
- Frontend: vanilla JS + vendored **uPlot** and **Tabulator** in `web/vendor/`,
  embedded with `embed.FS`. No build step, no CDN, no npm at runtime.
- All timestamps: UTC epoch ms in storage and API; convert to local only in the UI.
- Every module implements the `Module` interface from SPEC §3.1 and must
  degrade gracefully (unavailable + reason, never panic/exit).
- Follow the **safety rules in SPEC §10** — they are non-negotiable.
- Logging: structured (`log/slog`), level from config; no secrets in logs.
- Keep resource use low: no per-sample allocations in hot paths of the sniffer;
  batch SQLite writes (one transaction per collect cycle).

## Layout

```text
cmd/fbmon/            main
internal/core/        config, scheduler, runs, marks, incidents, eventbus, retention
internal/store/       sqlite, migrations, metric/point API, rollups
internal/web/         http server, API handlers
internal/report/      rule engine, rules, html/zip/ai output
internal/modules/<name>/   one package per module
internal/docker/      minimal docker socket client
web/                  index.html, js, css, vendor/
tools/loadgen/        load generator for tests
deploy/               Dockerfile, docker-compose.dev.yml, fbmon.example.yaml
deploy/examples/      truenas-full.yml, linux-firebird.yml, linux-system-only.yml, minimal.yml
                      (+ matching fbmon.yaml excerpts) — see SPEC §11
testdata/             recorded fixtures for parser/rule tests
```

## Milestones (build in this order, each must pass its acceptance check)

**M0 – Skeleton**
Repo layout, config loading (YAML + env), SQLite with migrations, module registry,
scheduler (light/detailed profiles, skip if still running), event bus, HTTP server
with embedded static page, `/api/health`, Dockerfile (multi-stage, alpine runtime).
Also create the compose examples in `deploy/examples/` exactly as in SPEC §11
(adjust only once real behaviour requires it, and update the SPEC with it).
✔ `docker compose up` shows an empty UI; `/api/health` OK; memory < 30 MB.
✔ Each example in `deploy/examples/` passes `docker compose -f <file> config`.

**M1 – Core UI**
Runs (start/stop, profile switch), marks (`POST /api/marks`, `GET /mark`),
modules page (state, enable toggle, reason), generic metric API
(`/api/metrics/query?names=&from=&to=&step=`), Timeline page with uPlot,
Events page framework with Tabulator (search/sort/filter/CSV).
✔ A dummy module produces a sine metric that appears on the timeline; marks show as lines.

**M2 – Host & storage basics**
Modules: `host` (incl. PSI), `disks` (incl. flush stats), `fsync-probe`.
✔ Values match `iostat -x` / `cat /proc/pressure/io` within 10 %; fsync-probe
shows clearly higher latency when the dev container is IO-throttled.

**M3 – Firebird polling**
Modules: `fb-header`, `fb-mon`, `fb-probe`. Firebird connection test in Settings.
✔ Against dev firebird:5: attachments/transactions/statements tables filled;
gap and tps charted; probe commit latency rises under IO throttling.

**M4 – Firebird via Docker**
Minimal docker client; modules `fb-trace` (live stream + parser), `fb-locks`,
`fb-log`; config watcher.
✔ Parser unit tests on fixtures (include real trace samples: statement finish,
procedure finish, commit, error, attach/detach). Lock-conflict scenario from
loadgen shows pending > 0.

**M5 – Network**
Modules: `net-latency` (afpacket, flow tracking, server response / client think
time, histograms, stall events), `tcp-stats` (netns + sock_diag, missing 8100
detection), `ping` (auto-discovered clients).
✔ With `tc netem delay 500ms` the server-response histogram shifts accordingly;
a simulated 5 s server delay creates one `net_stall` event; no duplicate packets.

**M6 – Incidents**
Triggers from SPEC §4.3, burst mode, immediate extra snapshots (full MON$,
lock dump, ss), incident detail page.
✔ IO-throttling scenario opens an incident automatically and closes it after
recovery; detail page shows all modules' data ±2 min.

**M7 – Reports**
Rule engine + rules R1–R11, `report.html` (print CSS), `ai/summary.md`,
`ai/summary.json`, CSV export, ZIP download, Reports page.
Privacy level `sql_detail: none` only (SPEC §7.4): statement kind + object name +
fingerprint, no SQL text/plans/params, no full lock dumps or MON$ snapshots;
optional client anonymization. Keep the `normalized`/`full` levels as an enum so
they can be added later.
✔ Each fault scenario from SPEC §12 yields the expected top verdict.
✔ Privacy test: grep of the generated ZIP finds no SQL text, no literal values
from the loadgen data, no plans.
Rule unit tests use fixture data.

**M8 – Platform modules**
`zfs` (ARC, txg), `smart` (incl. load-cycle rate, SMR detection), `cgroup`,
`truenas-jobs`.
✔ On TrueNAS: pool txg times visible; SMART of all disks listed; Firebird
container cgroup pressure charted.
Accepted 2026-12-14 on TrueNAS SCALE 25.10.8 without Firebird (SPEC §11.6): txg times
per pool, SMART of all 5 disks, cgroup of all app containers, scrub + hang mark → R9
top. Firebird container cgroup pressure is still to see on a NAS with Firebird.

**M9 – Hardening**
Retention & rollups, run compare, `keep` flag, settings page, error budgets,
resource check (light profile < 50 MB RAM, < 2 % CPU), README with deployment
steps for TrueNAS SCALE.
✔ 24 h soak test without memory growth.
Accepted TODO(soak) date on TrueNAS SCALE 25.10.8 (SPEC §11.6): 24 h soak with host, disks,
cgroup, zfs, smart, fsync-probe and truenas-jobs; RSS TODO(soak) MB at start and
TODO(soak) MB after 24 h, TODO(soak) fds throughout, TODO(soak) % CPU. Retention and
rollups, run compare, `keep`, Settings page and README done (PRs #23, #24, #26).

**M10 – Network watch** (ADR 007, SPEC §5.6)
In order, one PR each: (1) ping targets with name/layer/via, Network page, first-start
discovery (gateway, traceroute ISP hop, public defaults), neighbour suggestions,
`count: 1` for 1 s rounds; (2) `net_outage` events and incident trigger; (3) rule R14;
(4) net-path DNS and connect checks, link state; (5) `make image PLATFORM=linux/arm64`;
`deploy/examples/network-watch.yml` + `network-watch.fbmon.yaml`.
✔ Test network scenarios (SPEC §12): routerdown, ispdown, dnsdown, lanbox each give
R14 naming that part; unplugging this machine's cable gives "this machine's link".
✔ No address-range or port probing (SPEC §10 rule 8); no MAC address in a report ZIP.
✔ On a Raspberry Pi 4/5: runs, light profile within the resource target.
Accepted 2026-12-14: lab scenarios on k3s-1, cable test and resources on a Raspberry Pi 3
(SPEC §11.6); optional Pi tests (LAN device, router restart) not run.

**Later (not now):** windows-agent (`/api/agent/v1`), mysql modules,
notifications, `/metrics` endpoint, server-side PDF.

## Testing commands

```bash
make test          # go test ./...
make lint          # go vet + staticcheck
make test-fb       # Firebird and Docker tests incl. live ones against the dev firebird:5 (fb-dev)
make test-net      # network modules' live tests (capture, netlink, ICMP) in a privileged container
make dev-up        # docker compose -f deploy/docker-compose.dev.yml up -d (firebird:5 + fbmon + loadgen)
make scenario S=slowdisk|netdelay|lockwait|longtx|noindex   # fault + report, checks the top verdict (needs make test-up)
make netlab-up     # network lab: router, isp, internet, lanbox containers + fbmon on 127.0.0.1:18090
make scenario S=routerdown|ispdown|dnsdown|lanbox             # network watch faults → R14 (needs make netlab-up)
make image PLATFORM=linux/arm64                               # Raspberry Pi image fbmon:arm64 (needs qemu-user-static on x86)
make image         # build production image: fbmon:latest and fbmon:<version> (ADR 008)
make release-notes V=0.1.0                                    # that version's CHANGELOG section, for gh release (ADR 008)
```

## Done criteria for every change

- `go build`, `go vet`, tests pass.
- New module: prerequisite check, migration, UI panel/table, its data in the
  report (`internal/report`, ADR 003), at least one rule using it or an explicit
  "no rule" note, fixture test.
- No safety rule (SPEC §10) violated.
