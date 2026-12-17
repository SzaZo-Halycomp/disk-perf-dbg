# Changelog

Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [1.0.0] - 2026-12-17

### Added

- Retention and rollups (SPEC §4.4, M9): every hour the raw points are rolled up into
  1-minute rows; every night at 03:00, and at start, data past `raw_retention_days` /
  `rollup_retention_days` is deleted (kept runs and incident windows stay) and the
  database is optimized (a database made since then also gives free space back). The
  Timeline shows the rollups for older ranges. Until now nothing was ever deleted.
- `README.md`: what fbmon is, step-by-step install on TrueNAS SCALE, the other deploy examples,
  upgrade and rollback, using it during a hang, data retention and resource use, development.
- Runs page (M9): rename a run, edit its notes, keep it (its raw data is never deleted),
  and compare two runs: avg, p50, p95 and max of every metric side by side, biggest
  changes first. API: `PATCH /api/runs/{id}`, `GET /api/runs/compare?a&b`.
- Settings page (M9): edit the incident thresholds (0 switches a trigger off), the burst
  window, the mark keyword and the retention days. They are saved to `fbmon.yaml` (comments
  kept) and applied without a restart. API: `GET/PUT /api/settings`.
- Docker test button on the Settings page: checks the socket, counts running containers and
  looks up `firebird.container`. API: `POST /api/docker/test`.
- Database card on the Settings page: size, free pages, WAL, disk free and auto_vacuum mode,
  with a **Compact database** button (VACUUM). It pauses collection and the UI until it ends,
  and switches a database made before M9 to incremental auto_vacuum.
  API: `POST /api/store/compact`.

### Fixed

- Retention: the first cleanup on a large database no longer blocks writes for minutes
  (oldest point found through the index; no automatic `VACUUM` of an older database).

## [0.1.0] - 2026-12-14

First tagged release (ADR 008): milestones M0–M8 and M10 (network watch). M9
(hardening, 24 h soak) is still to come before 1.0.0.

### Added

- Versions and releases (ADR 008): SemVer tags `vX.Y.Z` on `main`; the build shows
  `v0.1.0` or `v0.1.0-3-gabc1234`, `make image` also tags `fbmon:<version>` so a NAS can
  go back, and `make release-notes V=X.Y.Z` prints a version's CHANGELOG section.
- Network watch, step 1 (ADR 007): a **Network** page to choose ping targets and place each
  on the path out (`lan`, `router`, `isp`, `internet`, and "behind" another device), with
  their current answer and RTT. It suggests the router (default route), the provider's first
  public hop ("Find ISP hop" runs a traceroute), public addresses and devices from the host's
  neighbour table; nothing is scanned. Saved in `modules.ping.targets`; ping uses the list from
  its next round and labels points with `target` and `layer`. `ping.discover: true` fills an
  empty list at the first start.
- Network watch, step 2 (ADR 007): **outages** of the configured ping targets. A target is
  down after 3 lost rounds in a row (no answer, or no route) and back after 2 answered rounds
  (`ping.down_after`, `ping.up_after`). Each outage is a row in the new Events table
  "Network outages" (`net_outage.csv` in reports), the Network page shows "down since", and
  an outage of a target with a layer opens an incident (trigger `net_outage`).
- Network watch, step 3 (ADR 007): report rule **R14 "Network path"** names the first part
  of the path that failed, from the outages and the targets that kept answering: the router
  (with "restart or power loss likely" when everything came back within 30 s–5 min), the
  line to the provider, the provider's network, or a device on the local network with the
  devices behind it. A target that only stops answering pings is not blamed.
- Network watch, step 4 (ADR 007): new module **net-path** (off by default): this
  machine's link (carrier, speed, addresses, default gateway), DNS lookups through the
  router and a public resolver, TCP connects to a few sites, and a traceroute every 10
  minutes and after each outage. Changes are listed in Events → "Network path changes".
  R14 now also names this machine's link, DNS (everywhere, or only the router's) and a
  single site that cannot be reached.
- Network watch, step 5 (ADR 007): `deploy/examples/network-watch.yml` and
  `network-watch.fbmon.yaml` (host, ping every 2 s with discovery, net-path; everything
  else off), `make image PLATFORM=linux/arm64` for a Raspberry Pi (image `fbmon:arm64`),
  and a network lab (`make netlab-up`, `deploy/netlab/`) with the scenarios
  `routerdown`, `ispdown`, `dnsdown` and `lanbox`.
- Network watch accepted on a Raspberry Pi 3 (M10): built on the Pi with Debian's Docker
  packages, unplugging its cable is reported as "This machine's own network link was down",
  and it runs in 27 MB of memory at about 1.3 % CPU. SPEC §11.6 has the Pi notes
  (Wi-Fi off, memory shown by `ps`, not `docker stats`).
- fbmon M2 modules: `host` (CPU user/system/iowait/steal, load, memory/swap, PSI
  avg10 and share of the interval from the totals), `disks` (iostat -x values per
  device including flushes f/s and f_await, device model/rotational/size as events),
  `fsync-probe` (count × 8 KiB pwrite + fdatasync per interval, min/avg/p95/max, slow
  fsync events and `probe.fsync_slow` bus events).
- Timeline shows the bottleneck charts first by default.
- fbmon M3 Firebird modules: `fb-header` (OIT/OAT/OST/Next, gap = Next − OAT, tps
  without fbmon's own transactions, database size, changes of forced writes, page
  size, sweep interval, page buffers, backup state, read-only and ODS in
  `config_change`), `fb-mon` (attachments, transactions and running statements from
  the MON$ tables, page and record rates, cache hit ratio; fbmon's own attachment
  left out), `fb-probe` (connect, SELECT 1, INSERT + COMMIT timed in an auto-created
  probe database with the monitored database's forced-writes setting; slow steps
  logged). All MON$ reads run in read-only read-committed transactions.
- Settings page: Firebird connection test (server version, ODS, forced writes,
  auth method, wire encryption). `firebird.role`, `wire_crypt` and `auth_plugin`
  config keys.
- `make test-fb` runs the live Firebird tests; `make test-up` also starts the dev
  Firebird and monitors it.
- fbmon M4 Firebird modules: `fb-trace` (trace session over the Services API, ADR 002:
  slow statements, procedures and triggers with plans and counters, failed statements
  with their error, commits and rollbacks over 100 ms, attach/detach in detailed
  profile; rates of statements, commits, connections, errors and lock conflicts;
  threshold follows the profile; parameters suppressed unless `log_params`),
  `fb-locks` (`fb_lock_print -o`: lock manager rates, mutex wait, owners waiting for
  a lock), `fb-log` (new `firebird.log` entries with a severity guess, from a bind
  mount or `docker exec tail`; firebird.conf changes recorded as config changes).
- Minimal Docker client over the unix socket that only runs `fb_lock_print`, `tail`
  and `cat firebird.conf` in containers (SPEC §10.5).
- New config keys: `modules.fb-trace.instance`, `modules.fb-log.timezone`,
  `mount_path`, `conf_path`.
- fbmon M5 network modules: `net-latency` (AF_PACKET capture of TCP headers on the
  Firebird ports with a kernel filter; server response time and client think time per
  connection, per-minute histograms per client, stall events and open-stall bus
  events, retransmits and resets; Services API long-poll connections such as
  fb-trace's own and Firebird's unanswered deferred packets are not counted as slow
  responses; `interface: auto` captures on the Firebird container's veth, or its
  bridge when the veth cannot be found), `tcp-stats` (RTT, retransmits, unacked and queues per
  connection from inside the Firebird container's network namespace, `/proc`
  fallback, clients without an event connection), `ping` (configured targets and the
  clients connected now according to tcp-stats and fb-mon, RTT and loss).
- New config keys: `modules.tcp-stats.ports`, `rtt_ms`; `modules.ping.count`,
  `max_targets`. `modules.net-latency.interface` defaults to `auto`.
- `make test-net` runs the network modules' live tests; the `make test-up` instance
  now runs on the host network with the capabilities the network modules need.
- `make test-up` / `make test-down`: a local test environment reachable from the LAN
  (`0.0.0.0:18080`); `make run` binds to `0.0.0.0` too.

- fbmon M6 incidents (SPEC §4.3): an incident opens automatically when a trigger
  fires (server response > 3 s, fb-probe commit or connect + SELECT 1 > 2 s, a
  single fsync > 500 ms, a statement running > 10 s, lock waits in 2 consecutive
  samples, a mark with the hang keyword) and closes 30 s after the last one. On
  open fbmon switches to the detailed profile for `burst_minutes`, runs one
  extra cycle of every module at once and stores the full lock table. New
  Incidents page, incident detail page (triggers, every module's events and
  charts ±2 min), incident bands on the Timeline, open incident in the top bar,
  `GET /api/incidents[/{id}]`.
- net-latency reports a request still waiting every 5 s; fb-probe reports a
  connect or commit step still running past its threshold, and slow steps that
  timed out or failed.

- fbmon M7 reports (SPEC §7): rule engine with verdicts R1–R11 (disk sync, lock
  wait, slow query, client-side delay, network, CPU/memory pressure, long
  transaction, event channel, config risk; R8/R9 wait for the platform modules),
  each with confidence, evidence and a next step. Reports for a run, an incident or
  a time range: self-contained `report.html` (print to PDF), `ai/summary.md`,
  `ai/summary.json`, `ai/data/*.csv`, `ai/README.md`, as a ZIP. Privacy level
  `sql_detail: none`: statements only by kind, object and fingerprint; no SQL text,
  plans, parameters, lock dumps or MON$ snapshots; optional PC-n client names.
  Reports page; verdicts and "Generate report" on the incident detail page.
- `make scenario S=slowdisk|netdelay|lockwait|noindex|longtx`: SPEC §12 fault
  scenarios against `make test-up`; each checks the report's top verdict. Recorded
  runs in `testdata/report/` replay in the tests.
- fbmon M8 platform modules: `cgroup` (per Docker container: CPU and throttling,
  memory against its limit, OOM kills, cpu/io/memory pressure, I/O), `zfs` (ARC size
  and hit ratio; every transaction group with its open/quiesce/wait/sync times, per
  pool sync max, dirty max and txg rate; pool state changes), `smart` (hourly
  smartctl without waking disks in standby: temperature, power-on hours, load cycles
  per hour, reallocated/pending sectors, CRC errors, APM, SMR detection; alerts on
  more than 20 load cycles an hour and on new bad sectors), `truenas-jobs` (TrueNAS
  jobs and pool scrubs/resilvers over the API, 25.04+ JSON-RPC or the older
  protocol; "heavy" jobs that load the pools).
- Rules R8 (ZFS stall: a slow txg sync while requests waited) and R9 (a TrueNAS
  background job during the problem); R6 also judges container throttling, memory
  limits and OOM kills; R11 names SMR disks that were written and high load-cycle
  rates. The report has a "NAS" section (pools, SMART, containers, jobs) and the new
  tables as CSV.
- `make scenario S=zfsstall` (throwaway pool behind a slow device → R8). `make
  test-up` gives the container read-only access to the host disks for smart, and the
  TrueNAS URL and key from `deploy/dev/truenas.env` when it exists.
- ZFS pool health (ADR 004): the image ships `zpool`; with `/dev/zfs` mapped, the zfs
  module reads `zpool status` each minute: per-device state, read/write/checksum
  errors and slow I/Os (ZFS devices table, `zfs.pool_errors`), the last scrub's
  result. Rule R12 "Pool health" and a pool device table in the report.
- ZFS write throttle metrics `zfs.tx_delayed_s` and `zfs.tx_over_max_s`; R8 shows
  them as evidence.
- Network interface throughput against link speed (`nic.*` in the host module) and
  rule R13 "Link saturated".
- Disks by stable ID (ADR 005): a Disks page lists the host's disks (model, serial,
  size, pool, current sdX) and saves which to watch, with a name for each, in
  `fbmon.yaml` (`disks.watch`; the first start saves all). Charts, SMART history and
  reports follow a disk when its sdX changes; a missing disk is shown, not an error.
  The container reads the host's `/dev` read-only with a `b *:* r` device rule instead
  of one `devices:` entry per disk, so an unplugged disk no longer stops it.
- Timeline charts grouped in collapsible sections (Firebird, Storage / ZFS, Network,
  Host, Containers); the chart picker is grouped the same way with all / none per
  section; a chart with more than 6 lines (containers) shows the 5 busiest and one
  "others" line.

### Changed

- R9 "Background job overlap" ranks first (90 %) when a scrub or other heavy job ran on
  the pool whose slow transaction group fired R8, and R8 names the job. Found on
  TrueNAS: a scrub made R8 the top verdict although the scrub was the cause.
- M8 accepted on TrueNAS SCALE 25.10.8 (without Firebird); SPEC §11.6 has the install
  notes (image over SSH, Custom App from the shell, API key in an env file).
- Event tables show numbers without float noise (7486 instead of 7485.8069…).
- Rules and report sections live in `internal/report` instead of the modules; the
  module interface no longer has `Rules()` and `ReportSection()` (ADR 003).

### Fixed

- ZFS pool devices named by partition UUID (every pool TrueNAS creates) are now linked to
  their disk in Events → ZFS devices; before, the disk column stayed empty.
- Timeline showed no charts when more than 50 were ticked (for example "all" in Firebird):
  it now asks the API in chunks of 50. Opening a section after a reload no longer throws.
- truenas-jobs no longer keeps a job RUNNING for ever when it drops out of the
  newest 200 jobs and TrueNAS then forgets it: R9 blamed a 5-day-old scrub.
- Reports list only the ZFS pools seen in the range, not every pool ever recorded.

- R4 (client delay) no longer blames connections that pause for the same time
  again and again (fbmon's own polling, monitoring tools, timers), even when a
  mark or an incident cuts one of those pauses short.

- net-latency stores client think-time events only around incidents and marks
  instead of one for every idle connection.
- ping no longer pings clients that disconnected while fb-mon or tcp-stats saw no
  client at all, and a target that does not answer within the cycle's budget
  counts as loss instead of failing the whole cycle.
- An active run is resumed before the modules start, so the first cycle uses the
  run's profile (no "cycle skipped" warning at startup).
- fbmon M1 core UI: runs (start/stop with profile switch, resumed after restart),
  manual profile switch, marks (`POST /api/marks`, `/mark` bookmark page, "hang"
  keyword event), Modules page with an enabled switch that is saved to `fbmon.yaml`
  (comments kept) and applied live, metric catalog and bucketed query API
  (`/api/metrics/query`), Timeline page with uPlot (shared cursor, marks as lines,
  gaps shown, drag to zoom), Events page with Tabulator (search, filters, sort,
  CSV, "show on timeline").
- `demo` module: sine and sawtooth test signal, off by default.
- Vendored uPlot 1.6.32 and Tabulator 6.7.1 (MIT) in `web/vendor/`.
- fbmon M0 skeleton: YAML config with defaults and env overrides, SQLite store
  (WAL, migrations, batched metric writes), module registry and manager,
  light/detailed scheduler with skip-if-running and per-cycle budget, event bus,
  HTTP server with `/api/health` and an embedded empty UI.
- `deploy/Dockerfile` (alpine runtime, `fbmon -healthcheck`), `deploy/fbmon.example.yaml`,
  compose examples in `deploy/examples/` and `deploy/docker-compose.dev.yml` (SPEC §11).
- `Makefile` with `build`, `test`, `lint`, `image`, `dev-up`, `compose-check`; runs Go in
  Docker when no local toolchain is installed.
- Team workflow (0c456f3) installed on 2026-12-07.
