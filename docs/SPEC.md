# fbmon — System & Firebird Bottleneck Monitor

Specification v0.1 — planning document for building with Claude CLI.

## 1. Purpose

A single Docker container with a web UI that:

1. continuously (24/7, light) and on demand (test sessions, detailed) collects
   measurements from the host, disks, ZFS, network and Firebird;
2. stores everything in a local SQLite database;
3. shows it on a timeline with marks/incidents, plus searchable/sortable tables;
4. detects "hangs" automatically and records extra detail around them;
5. generates a report — a human-readable HTML/PDF and a machine-readable bundle
   for AI analysis — that names the bottleneck with evidence.

Origin: debugging PTS (Optopol) freezes on Firebird 5 in Docker on TrueNAS SCALE.
The root cause (commit waiting 28 s on SMR-disk fsync) was found by manually
correlating: network request/response gap + no running statement + no lock wait +
disk flush latency 150–250 ms. fbmon automates exactly this correlation.

Second use, **network watch** (ADR 007, §5.6): in a home or small office network,
find where it breaks (this machine's cable, a Wi-Fi access point or switch, the
router, the ISP line, upstream, DNS) when the people there can only say "no internet".

### Non-goals (for now)

- No login / multi-user (LAN debug tool).
- No notifications (designed so they can be added later).
- No packet payload storage — timing and sizes only.
- No modification of the monitored application database (read-only, see §10).
- No network scanning and no changes to network devices (network watch only pings,
  traces, resolves and connects; §10 rule 8).

## 2. Key decisions

| Topic | Decision |
|---|---|
| Language | Go (low resource use, single static binary). Prefer CGO-free libraries. |
| Storage | SQLite (WAL mode), pure-Go driver `modernc.org/sqlite`. One file: `/data/fbmon.db`. |
| Web | Go `net/http`, static frontend embedded with `embed.FS`. Vanilla JS + **uPlot** (charts) + **Tabulator** (tables). All JS/CSS vendored — no CDN (LAN may be offline). |
| UI language | English |
| Config | `/config/fbmon.yaml` + environment overrides for secrets. Editable from the UI (writes the YAML). |
| Time | Store UTC epoch milliseconds everywhere. Display in local time (`TZ` env). |
| Auth | None. Bind address configurable. |
| Image | Multi-stage build → small runtime (alpine + `smartmontools`). |
| Resource target | Light profile: < 50 MB RAM, < 2 % of one CPU core. |

## 3. Architecture

```text
            ┌──────────────────────── fbmon container ──────────────────────────┐
            │                                                                    │
 browser ──►│  HTTP server ── API ── Web UI (embedded)                           │
            │       │                                                            │
            │   Core: config · scheduler · runs · marks · incidents · retention  │
            │       │            · report engine (rules) · module registry       │
            │       │                                                            │
            │   Modules (each: prereq check, collect, tables, UI panel)          │
            │   host disks cgroup zfs smart truenas-jobs fsync-probe             │
            │   net-latency tcp-stats ping                                       │
            │   fb-mon fb-header fb-probe fb-trace fb-locks fb-log               │
            │       │                                                            │
            │   Storage: SQLite (WAL) /data/fbmon.db                             │
            └────────────────────────────────────────────────────────────────────┘
               │ /host/proc, /host/sys (ro)   │ docker.sock   │ host network
               ▼                              ▼               ▼
            kernel stats, PSI, ZFS kstat   Firebird container  Firebird :3050/:8100, clients
```

### 3.1 Module interface (Go)

```go
type Module interface {
    Name() string                       // "fb-mon"
    Group() string                      // "firebird"
    Describe() ModuleInfo               // title, description, metrics, event tables
    Migrations() []string               // CREATE TABLE ... for its own tables
    Check(ctx) PrereqResult             // available / unavailable + reason (shown in UI)
    Start(ctx, env ModuleEnv) error     // env: store, config, clock, logger, event bus
    Stop(ctx) error
    Collect(ctx, profile Profile) error // called by scheduler (polling modules)
}
```

Verdict rules and report sections are not module hooks: they live in the report
engine (`internal/report`), because most verdicts combine several modules
(ADR 003).

- Streaming modules (net-latency, fb-trace) run their own goroutine from `Start` and
  ignore `Collect`.
- A module whose `Check` fails is shown as **"not available: <reason>"** and never
  crashes the app. This is what lets fbmon run on a host without Firebird or ZFS.
- Modules publish to an internal **event bus** (e.g. `net.stall`, `probe.slow`) used by
  the incident detector.

### 3.2 Profiles

Every polling module has two intervals:

| Profile | When | Typical interval |
|---|---|---|
| `light` | always (24/7) | 30–60 s |
| `detailed` | during a test run, and for N minutes after an incident ("burst") | 2–10 s |

Example defaults are in §8.

## 4. Core features

### 4.1 Runs

- A **run** = a named time range (e.g. "PTS save test after NVMe").
- The background 24/7 collection is an implicit run named `background`.
- Start/stop from the UI; starting a run switches all modules to `detailed`.
- Fields: id, name, notes, started_at, ended_at, profile, keep (bool; kept forever).
- API: `GET /api/runs`, `POST /api/runs` `{name, notes, profile}`, `POST /api/runs/stop`,
  `PATCH /api/runs/{id}` `{name?, notes?, keep?}`, `GET /api/runs/compare?a&b`.
- Compare: for every metric with data in either run, count, avg, p50, p95, p99 and max
  from the raw points (an active run counts up to now). Where the raw points are past
  retention, avg and max come from the 1-minute rollups and the percentiles are left
  out. The Runs page sorts by the change of p95 from the older run to the newer one.

### 4.2 Marks

- Manual timestamps with a note and optional source (PC name).
- Created from: UI button, `POST /api/marks`, and a **simple GET link**
  `GET /mark?note=hang&pc=reception` (bookmark-able on client PCs; returns a tiny
  "mark saved" page).

### 4.3 Incidents (automatic hang detection)

An incident opens when any trigger fires:

| Trigger | Default threshold |
|---|---|
| net-latency: server response time for a request | > 3 s |
| fb-probe: commit time | > 2 s |
| fb-probe: connect + `SELECT 1` time | > 2 s |
| fsync-probe: single fsync | > 500 ms |
| fb-mon: statement running | > 10 s |
| fb-mon/fb-locks: lock pending | > 0 for 2 consecutive samples |
| ping: outage of a target that has a layer (§5.6) | 3 lost rounds in a row |
| manual mark containing "hang" (configurable keyword) | — |

On open: switch to `detailed` for `burst_minutes` (default 10), take an **immediate
extra snapshot** in every module (MON$ full, full lock dump, `ss`), record the
incident window. Incident closes when no trigger fired for 30 s.
Stored: id, opened_at, closed_at, triggers (JSON), max values, linked run.

How it works:

- The detector (`internal/core/incidents.go`) listens on the event bus. Trigger
  events: `net.stall` / `net.stall_open` (`duration_ms` / `waiting_ms`),
  `probe.commit_slow` / `probe.connect_slow` (`ms`), `probe.fsync_slow`
  (`latency_ms`), `fb.long_statement` (`duration_ms` of the longest statement,
  from fb-mon), `locks.pending` (`samples` = consecutive samples with waiting
  owners, from fb-locks) and `mark.keyword`. Each is compared with
  `incidents.thresholds`.
- A hang still going on keeps the incident open: net-latency reports a request
  still unanswered after `stall_ms` and again every 5 s; fb-probe publishes a
  connect (+ `SELECT 1`) or commit step still running past its threshold, again
  every 5 s, and a step that timed out or failed after its threshold.
- `opened_at` is when the problem began (the event's time: the start of the
  request, step or statement), not when it was detected; `closed_at` is the last
  trigger's time. A trigger keeps the detailed profile for `burst_minutes` from
  that trigger on.
- On open, every polling module runs one extra cycle at once (`Scheduler.Kick`:
  MON$ tables, `ss`-like socket list, lock header) and modules with an extra
  snapshot take it (fb-locks: `fb_lock_print -a` into `fb_lock_dump` with the
  incident id).
- Per trigger kind the incident keeps: count, first and last time, worst value
  and where it was seen (client, process), threshold, whether it is still going
  on, last error message. `summary` lists the kinds by how far they went over
  their threshold. An incident left open by a restart is closed at its last
  trigger.
- Bus events `incident.opened` and `incident.closed`. API: `GET /api/incidents?from&to`,
  `GET /api/incidents/{id}` (with the detail page's range, ±2 min), and the open
  incident in `GET /api/status`.

### 4.4 Retention & rollups

- Raw detail: 14 days (`raw_retention_days`).
- 1-minute rollups (min/avg/max/count per metric): 365 days (`rollup_retention_days`).
- Runs with `keep = true` and their raw data: never deleted.
- Raw data within ±2 min of an incident (its detail page's range): kept as long as the
  rollups.
- Incidents, marks, runs and reports themselves: never deleted.
- Module tables declare their retention: raw by default; small or rare ones
  (`net_outage`, `net_path_change`, `config_change`, `smart_snapshot`, `truenas_job`,
  `fb_log`) as long as the rollups; `disk_info`, which is written only on a change,
  forever.
- Hourly: the whole minutes older than 5 min are rolled up, 15 min per transaction.
- Nightly at 03:00 (`server.timezone`), and once at start: rollup, delete (5,000 rows per
  transaction, so the collectors can write between them), `PRAGMA optimize`,
  `PRAGMA incremental_vacuum`. Nothing is deleted when the rollup failed. The log line
  `cleanup done` gives the counts and the free space inside the file (`free_mb`).
- A database made before M9 has no auto_vacuum: it reuses its free pages for new rows,
  so it stops growing but does not shrink. fbmon never runs `VACUUM` by itself: on a
  1.2 GB database it blocked every write for about two minutes (k3s-1).
- **Compact database** (Settings page, `POST /api/store/compact`) runs `VACUUM` on request:
  it gives the free pages back to the disk and turns on incremental auto_vacuum in a pre-M9
  database. It holds the only connection, so collection and the UI wait until it ends
  (40 s for 1.2 GB on the dev host; collectors log `context deadline exceeded` meanwhile).
  It runs in the background (answer 202; a second request gets 409) and is refused when the
  disk has less free space than the file's size. `GET /api/settings` shows `db.compacting`
  and `last_compact`.
- The Timeline reads the rollups before the raw cutoff (the last delete's
  `now - raw_retention_days`) and raw points after it. Reports and rules read raw points
  only, so a report on an older range has only what was kept.
- Measured on k3s-1 with 3.5 M points (20 series at 2 s, 4 days): rollup 80 ms per
  hour of data, delete 45 ms per 5,000 rows, timeline over 4 days 0.5 s.

## 5. Modules

Each entry: what it measures · source · prerequisites · stored data.
"Metric" = numeric time series (generic tables, §6.1). "Events" = rows in a
module table (§6.2).

### 5.1 Host group

**host** — CPU (user/system/iowait/steal), load, memory/swap, **PSI**
(`/proc/pressure/{cpu,io,memory}` some/full avg10 and total-delta), and the
throughput of the physical network interfaces and bonds (`/host/proc/1/net/dev`,
link speed from `/host/sys/class/net/<if>/speed`): `nic.rx_mbit_s`, `nic.tx_mbit_s`,
`nic.util_pct` (busier direction / link speed), `nic.drops_s`, label `iface`.
Source: `/host/proc`, `/host/sys`. Prereq: `/host/proc` mounted. Metrics only.

**disks** — per block device (sd*, nvme*, zd*; filter configurable): r/s, w/s,
rkB/s, wkB/s, r_await, w_await, **f/s, f_await** (flush), aqu-sz, %util — computed
from `/host/proc/diskstats` deltas (kernel ≥ 5.5 for flush fields). Also device
model/rotational/size from `/host/sys/block`. Prereq: `/host/proc`, `/host/sys`.

**cgroup** — per container (name from Docker API): CPU usage & throttling,
memory current, `io.pressure`, `cpu.pressure`, `memory.pressure`, io.stat.
Source: `/host/sys/fs/cgroup` (cgroup v2). Prereq: cgroup v2 + docker.sock
(to map container names). Metrics.
As built (M8): all running containers (at most 50), or `modules.cgroup.containers`;
the cgroup is `system.slice/docker-<id>.scope` (systemd driver), `docker/<id>`
(cgroupfs) or the path in `/proc/<pid>/cgroup`. Metrics `cg.cpu_pct` (100 % = one
CPU), `cg.throttled_pct`, `cg.mem_mb`, `cg.mem_limit_pct` (with a limit),
`cg.oom_kills`, `cg.psi_some_pct`/`cg.psi_full_pct{resource}` (share of the
interval, from the totals), `cg.io_{r,w}_s`, `cg.io_{r,w}kb_s`.

### 5.2 Storage group

**zfs** — per pool: ARC size & hit ratio (`/host/proc/spl/kstat/zfs/arcstats`),
**txg sync times** (`/host/proc/spl/kstat/zfs/<pool>/txgs`: per txg otime, qtime,
wtime, stime, ndirty), pool read/write latency (via `zpool iostat -lpy` if the binary
is available, otherwise kstat only). Prereq: `/host/proc/spl/kstat/zfs`. Metrics +
events (txg with sync time > 2 s).
As built (M8): every committed txg goes to `zfs_txg` (the kstat keeps only the last
100, so each poll records the new ones). A txg's time is when its sync finished:
`birth` + open + quiesce + wait + sync, converted with `CLOCK_MONOTONIC_RAW` (the
clock of `birth`; `/proc/uptime` drifts from it by seconds after weeks). Metrics
`zfs.arc_size_mb`, `zfs.arc_target_mb`, `zfs.arc_hit_pct`, and per pool
`zfs.txg_sync_max_ms`, `zfs.txg_dirty_max_mb`, `zfs.txg_per_min`; pool state changes
go to `config_change`. Syncs over `slow_txg_ms` (2000) are logged. The write
throttle from the `dmu_tx` kstat: `zfs.tx_delayed_s` (writes slowed down) and
`zfs.tx_over_max_s` (writes stopped at `zfs_dirty_data_max`).
Pool health (ADR 004): with the `zpool` binary (in the image) and `/dev/zfs`,
`zpool status -j` runs each minute: `zfs.pool_errors` and `zfs.pool_slow_ios` per
pool, a `zfs_vdev` row (state, read/write/checksum errors, slow I/Os) whenever a
device changes, and the last scrub/resilver and the pool's status line in
`config_change` (`zfs pool <pool> scan|status`). Without them it is skipped.
A device's disk comes from its devid, else its path; a `/dev/disk/by-*` path (TrueNAS
names pool members `/dev/disk/by-partuuid/<uuid>` and gives no devid) is followed in
the host's `/dev` to the partition and its disk.
Pool latency from `zpool iostat` is not built.

**smart** — hourly `smartctl -j -A -i` per disk: model, SMR flag (from model family /
zoned device), temperature, Power_On_Hours, **Load_Cycle_Count delta per hour**,
reallocated/pending sectors, CRC errors, APM level (`hdparm -B` if available).
Prereq: smartctl + device access (the host's `/dev` read-only at `/host/dev`, a
`b *:* r` device cgroup rule and SYS_RAWIO; or privileged).
Events: snapshot rows + alerts (new reallocated, load cycles > 20/h).
As built (M8, ADR 005): `smartctl -j -d sat|scsi|nvme -i -A -g apm -n standby` per
watched disk (`disks.watch`), on its current node under `/host/dev`. A disk in standby
is not woken (state `standby`). The load-cycle rate is kept per disk ID. SMR: a zoned device, "SMR" in smartctl's drive database family,
or a known drive-managed SMR model (WD EFAX/EZAZ/SPZX/NPZZ, Seagate DM004–DM008,
Archive, 2.5" LM, Toshiba P300 4/6 TB, DT02, MQ04, L200). APM from smartctl (no
hdparm). The load-cycle rate needs 15 min between readings and survives restarts.
The disk's stable ID (it holds the serial) is stored locally but never exported in a
report ZIP; default disk names show the serial's last 4 characters.

**Disks by ID (ADR 005).** Disks are watched by a stable ID, the preferred
`/dev/disk/by-id` name (`ata-<model>_<serial>`, `nvme-…`, then `scsi-`, `wwn-`,
`usb-`), never by sdX. `disks.watch` in `fbmon.yaml` lists `{id, name}`; the first
start saves every disk found, later disks wait on the **Disks** page until ticked
(`GET/PUT /api/disks`). The disks and smart modules read only watched disks, label
their metrics `disk=<name>`, and follow a disk when its sdX changes; zvols and other
devices keep `dev=`. A watched disk that is gone is "missing" (no error, the container
still starts: no per-disk `devices:` entries). ZFS device rows carry the disk name
(from zpool's `devid`). `disk_info` records each disk's ID, name and current sdX.

**truenas-jobs** — running/finished jobs: scrub, resilver, snapshot, replication,
cloud sync, app updates. Source: TrueNAS API (API key in env; websocket JSON-RPC
`core.get_jobs`, `pool.query` scan status). Prereq: API key configured.
Events: job start/end/name/state. Used by rule R9.
As built (M8): JSON-RPC 2.0 at `/api/current` (TrueNAS 25.04+), else the older
protocol at `/websocket` (24.x); one short session per poll, `auth.login_with_api_key`.
The newest 200 jobs and each pool's scan (scrub/resilver, as `pool.scan.<kind>`) are
upserted into `truenas_job` by job id. `heavy` marks jobs that load the pools
(scrub, resilver, snapshots, replication, cloud sync, rsync, app and system
updates). URL from `url` or the variable named by `url_env` (default `TRUENAS_URL`);
TLS is verified unless the URL is localhost or `tls_verify: false`. Metrics
`truenas.heavy_jobs_running`, `truenas.scan_running{pool,scan}`.

**fsync-probe** — every interval: N × (pwrite 8 KiB + fdatasync) to
`<probe_dir>/.fbmon-fsync` on the **same dataset as the database**; records
min/avg/max/p95 latency. Prereq: `probe_dir` mounted read-write. Metrics + events
(single fsync > threshold).

### 5.3 Network group

**net-latency** (sniffer, no payload stored)

- Captures TCP on configured ports (default 3050, 8100) with AF_PACKET
  (`github.com/gopacket/gopacket/afpacket`, the maintained CGO-free fork) on a
  configured interface. A kernel BPF filter keeps only TCP segments on those ports
  and cuts each one after its headers (134 bytes), so no payload reaches fbmon.
  **Pick one interface** (e.g. the Docker bridge or the host NIC) — capturing on
  all interfaces duplicates packets (veth + bridge). `interface: auto` (default)
  uses the host side of the Firebird container's veth: every packet to or from
  Firebird crosses it once, including traffic from other containers on the same
  bridge, which a capture on the bridge device does **not** see (the bridge switches
  those frames between its ports; only traffic to or from the host reaches the
  bridge device's tap). Finding the veth needs docker.sock, `pid: host` and
  CAP_SYS_ADMIN; without the last two `auto` falls back to the bridge
  (`br-<network id>` or `docker0`) and says so in the module's reason. `auto`
  refuses a container on the host network or on several networks (set the interface
  then), and is resolved again whenever the capture reopens (a re-created container
  has a new veth). The same segment seen twice within 2 ms is dropped and counted
  (`net.capture_dups`).
- Per TCP flow (client ip:port ↔ server port) tracks payload-carrying packets only
  (ignore pure ACKs):
  - **server response time** = first server payload after an unanswered client
    payload − time of the first unanswered client payload;
  - **client think time** = first client payload after a server payload − that
    server payload time (long values = PTS/PC busy, not the server); main port only
    (on the event port the server pushes and the client answers). Every idle
    connection makes one, so these events are stored only around incidents and
    marks: while an incident is open, 2 min after it closes or after a mark, and
    the ones that ended up to 2 min before an incident opened or a mark was set
    (buffered until then). `net.client_gap` is still published for each;
  - bytes per direction, packets, RST/FIN, retransmissions (seq already seen).
- **Services API long-polls are not measured.** A service client (fb-trace, gbak or
  nbackup through the service manager, other monitors) reads with
  `isc_info_svc_timeout`: the server holds each small query until it has output or
  the timeout (1 s for the Go driver) runs out, so an idle trace session looks like
  a 1 s "server response" every second. A connection that answers a small request
  (≤ 64 bytes) after 1 s ± 60 ms twice in a row is marked a service poll: its
  responses are kept out of the histogram, stalls and triggers
  (`net.service_polls` counts such connections). A single such answer is held back
  and counted normally when the next response is not poll-like. The connections
  cannot be told apart by content: wire encryption hides it, and service
  attachments are not in `MON$ATTACHMENTS`.
- **Deferred packets are not requests.** Firebird clients send small packets the
  server does not answer (deferred operations, "lazy send", e.g. freeing a
  statement). Normally the next request follows at once; a client that goes idle
  after one leaves it unanswered until its next request, maybe minutes later. So
  unanswered data of at most 16 bytes is never reported as an open request, and when
  the client sends more data more than 200 ms later, the timing restarts there (a
  client waiting for an answer sends nothing else on the connection). A slow
  8-byte request such as a commit is still measured when its answer comes, but not
  reported while open (fb-probe covers slow commits).
- Stores: per-minute per-client histograms (buckets <10, <50, <100, <250, <500 ms,
  <1, <2.5, <5, <30 s, ≥30 s) + count/sum/max/retransmits; events for every server
  response > `stall_ms` (default 1000) and client think time > `client_gap_ms`
  (default 5000): ts, client ip, port, direction, duration, bytes before/after.
  A request still unanswered after `stall_ms` is published at once
  (`net.stall_open`), before its response arrives, and again every 5 s while it
  waits. Metrics every 10 s per port:
  requests/s, response avg/p95/max, retransmits/s, resets; max response per client.
  **Never stores payload.** Optional (later): last 60 s ring of packet headers
  (time, direction, length, flags) dumped to the incident record.
- Prereq: host network mode + CAP_NET_RAW.

**tcp-stats** — every interval, for sockets on server ports (`ports`, default 3050,
8100) in the Firebird container's network namespace: per connection RTT, rttvar,
retransmits, unacked, send/recv queue, state (netlink `SOCK_DIAG` via
`github.com/vishvananda/netlink` inside the container netns opened from
`/proc/<pid>/ns/net` with `github.com/vishvananda/netns`). Also detects **missing
8100 event connection** per client (a client on the first port with no connection
on another: `tcp.clients_without_events`). `tcp_conn` rows: in light only
connections with something to see (new retransmits, unacked or queued data, RTT >
`rtt_ms`, default 50); in detailed all of them. Publishes the client addresses on
the bus (`clients.seen`) for ping. Prereq: docker.sock (to find PID) + `pid: host` +
CAP_SYS_ADMIN, CAP_NET_ADMIN. If unavailable: fallback to `/proc/<pid>/net/tcp`
(or `/host/proc/…`; states and queues only).

**ping** — ICMP to configured targets and **auto-discovered client IPs** (the
`clients.seen` events of fb-mon attachments and tcp-stats: only the clients in each
module's latest list, so a PC that disconnected is not pinged into 100 % loss; a
module's list expires after 10 min without updates; loopback skipped; at most
`max_targets`, default 64), `count` echoes
(default 3, 200 ms apart; 1 allowed, so a round fits a 1 s interval) per target every
interval: RTT avg/max, loss per target.
`github.com/prometheus-community/pro-bing`. Prereq: CAP_NET_RAW (raw ICMP), or the
kernel's unprivileged ICMP sockets (`net.ipv4.ping_group_range`).
A target is an address string or `{addr, name, layer, via}` (ADR 007, §5.6); metrics
carry `ip` and, when set, `target` (the name) and `layer`. Events `net_outage` (ts_start,
ts_end, target, layer, lost): down after 3 lost rounds in a row, up after 2 answered
rounds; only for configured targets, not auto-discovered clients.
As built: a round is lost when no echo came back or none could be sent (no route, so
this machine's own link counts); such a configured target is charted as 100 % loss.
The row is written when the target goes down, updated every round (`duration_ms`,
`rounds`, `lost`) and closed at the first answered round of the recovery; a row left
open by a restart is closed at its last round. While down, the event fires the trigger
every round, and once more when the target is back. The Network page shows "down since".

**net-path** (ADR 007; off by default, on in the network watch config) — what ping
cannot see, every interval (default light 10 s, detailed 5 s):

- **link** of this machine: carrier, operstate and speed of the interface with the
  default route (`/host/sys/class/net`), its addresses and the default route
  (`/host/proc/net/route`); a change is a `net_path_change` event. Metrics
  `link.up` (0/1).
- **path**: the default gateway, and a traceroute (TTL-limited ICMP echo, at most 8
  hops, 1 probe per hop) every `trace_every` (default 10 min) and after each outage
  ends; the first public hops are the ISP. A changed ISP hop list is a
  `net_path_change` event. Needs CAP_NET_RAW.
- **dns**: resolve each of `dns.names` (default `example.com`, `cloudflare.com`)
  through each of `dns.servers` (default `gateway` = the router, and `1.1.1.1`) with a
  2 s timeout. Metrics `dns.ms`, `dns.fail` (labels name, server).
- **connect**: TCP connect to each of `connect` (default `1.1.1.1:443`,
  `www.google.com:443`), closed at once without sending data, 3 s timeout. Metrics
  `connect.ms`, `connect.fail` (label target).
- **neighbours**: the host's neighbour table (`/host/proc/net/arp`) as suggestions for
  the Network page (address, MAC, vendor prefix when known); read, never probed.

As built: `link.up` is 1 with carrier and operstate up (or unknown); with no default
route (DHCP dropped it with the cable) the last interface is read. `path.route` is 1
with a default route. DNS asks for an A record over UDP straight to the server (no
search domains, cache or `/etc/hosts`); `gateway` with no default route counts as
failed. A connect to a host name resolves it first (IPv4 preferred) and times only
the handshake. The traceroute goes to 1.1.1.1 (8 hops, 700 ms a hop) at start, every
`trace_every` and when an outage ends, at most once a minute; a trace with no answer
records nothing. Without CAP_NET_RAW the rest runs. `net_path_change` rows: kind
`link`, `address`, `gateway`, `hops` (old, new). The neighbour suggestions come from
the Network page (step 1), not from this module.

### 5.4 Firebird group

Connection: pure-Go driver `github.com/nakagami/firebirdsql` (verify: Srp/Srp256
auth and wire encryption against Firebird 5; fall back to `wire_crypt=false` +
Legacy_Auth if needed). Connection settings in config (host, port, database path or
alias, user, password from env, role). All queries run in **read-only, read
committed** transactions. A module skips cleanly if the server is unreachable.

**fb-header** — from `MON$DATABASE` (no gstat needed): page size, ODS, forced
writes, sweep interval, OIT, OAT, OST, Next transaction, pages, page buffers,
backup state, creation date. Derived: **gap = Next − OAT**, **tps** = Δnext/Δt.
**Config watcher**: event when forced writes, page size, sweep interval or
`firebird.conf` hash (via fb-log's docker access) change.

**fb-mon** — `MON$ATTACHMENTS`, `MON$TRANSACTIONS`, `MON$STATEMENTS`,
`MON$IO_STATS`, `MON$RECORD_STATS` (per attachment):

- attachments: id, user, role, remote address/process/pid, protocol, auth method,
  charset, connected since, state, system flag;
- transactions: id, attachment, started, age, isolation, lock timeout, read-only;
- running statements (state ≠ 0): attachment, transaction, started, duration,
  SQL text (truncated, configurable length), plan if available;
- io/record deltas: reads, writes, fetches, marks; cache hit = 1 − reads/fetches;
  record inserts/updates/deletes/backouts/purges/expunges (garbage indicators).
Light: aggregates + oldest-transaction per client. Detailed: full rows.
Uses its own attachment; always exclude `CURRENT_CONNECTION`.

**fb-probe** — synthetic workload in a **separate probe database**
`<probe_db_path>` (default: `fbmon_probe.fdb` next to the monitored DB, same
dataset; created automatically if missing; forced writes = same as monitored DB):

- connect time; `SELECT 1 FROM RDB$DATABASE` time;
- `INSERT` one row + `COMMIT` time (**commit latency**);
- deletes rows older than 1 h.

A cycle may run past its interval (up to 30 s; skipped cycles are fine): a step
cut off at that limit is stored with its time so far, as a lower bound, so a
stuck commit shows as a value, not as a gap.
Never touches the application database. Prereq: CREATE DATABASE right (SYSDBA).

**fb-trace** — Firebird trace session, named `fbmon-<instance>`:

- config: `log_connections`, `log_transactions` (**to get COMMIT/ROLLBACK
  durations**), `log_statement_finish`, `log_procedure_finish`,
  `log_trigger_finish`, `log_errors`, `log_warnings`, `print_perf`, `print_plan`,
  `time_threshold` (light 1000 ms / detailed 200 ms), `max_sql_length`,
  database pattern (config).
- transport: the Firebird **Services API** through the Go driver's trace manager,
  with the configuration passed as a string and the output streamed live (ADR 002).
  `docker exec fbtracemgr` is not used: fbtracemgr reads its configuration only from
  a file inside the Firebird container. Parameters are suppressed with
  `max_arg_count = 0` unless `log_params` is on, and the parser drops them too.
- parser: splits trace blocks into events: ts, event type, attachment id,
  user:role, client ip, process, transaction id/isolation, duration ms, reads,
  writes, fetches, marks, records, SQL text, params (optional, off by default —
  may contain patient data), plan, error codes/messages. Commits are stored only
  above `commit_threshold_ms` (default 100). Attach/detach events are counted, not
  stored, in light profile.
- lifecycle: on start, stop a stale session with the own name `fbmon-<instance>`
  (`instance` from config, default `main`: stable across container re-creation; two
  fbmon on one server need different names); stop own session on shutdown;
  restart automatically if the stream ends, and at once with the new threshold
  when the profile changes. `time_threshold` filters only statement, procedure,
  function and trigger events: transactions, connections and errors always
  arrive, so their rates are exact. fbmon's own attachments are dropped.
- Prereq: Firebird reachable on `host:port`, a user with trace rights (SYSDBA).

**fb-locks** — `docker exec <fb-container> fb_lock_print -d <db> -o`
(fallback `-a`): header counters (enqs, converts, rejects, blocks, deadlocks,
acquires, acquire blocks, mutex wait %) as **rates**, owners count, owners with
pending requests (list). On incident: full dump stored as text.
Prereq: docker.sock.

**fb-log** — new lines of `firebird.log` (path in container; read via a read-only
bind mount if configured, else `docker exec tail`), parsed into events: ts, host,
message, severity guess. Reads the last 256 KiB each cycle and continues after the
end of the previous read (kept in the DB, so a restart neither repeats nor skips);
the first run imports that window. Log times are the server's local time, read in
`timezone` (default UTC). Also runs the **firebird.conf watcher** (`cat
firebird.conf`): each active setting is recorded in `config_change` (first read =
baseline; later additions, edits and removals are changes). Prereq: mount or
docker.sock.

### 5.5 Later (keep the door open)

- **windows-agent**: small Windows service/exe on client PCs that detects
  "Not responding" of a configured process (e.g. `PTS.exe`, via `IsHungAppWindow`),
  sends marks/incidents, ping and process CPU to `POST /api/agent/...`.
  Reserve API namespace `/api/agent/v1` now.
- **mysql-***: equivalents of fb-mon/fb-probe/slow log for MySQL/MariaDB.
- **notifications**: ntfy / Telegram / email on incident open/close (subscribe to
  the event bus).
- **/metrics**: Prometheus exposition of current values (for Grafana).
- **Wi-Fi signal** for network watch on a Wi-Fi-connected machine: RSSI, bitrate,
  retries per interface (`/proc/net/wireless`, nl80211).

### 5.6 Network watch (ADR 007)

A second use of fbmon: one container on an always-on, wired Linux machine (PC or
Raspberry Pi) inside the network to watch, with `deploy/examples/network-watch.yml`
(§11.7). Its config enables `host`, `ping` and `net-path` only, pings every 2 s
(light) / 1 s (detailed) with `count: 1`, and keeps raw data 7 days.

**Layers.** Each target sits on the path out of the network:

| Layer | What | Found by |
|---|---|---|
| `lan` | device in the network: access point, switch, TV, printer, NAS | suggested from the neighbour table; ticked on the Network page |
| `router` | the default gateway | default route |
| `isp` | the first public hops after the router | traceroute |
| `internet` | public addresses, e.g. `1.1.1.1`, `8.8.8.8` | defaults |

`via` names the target a `lan` device hangs behind (TV via access point), so one
dead access point is not reported as many dead devices.

**First start.** With `discover: true` (the network watch config) and no targets
saved, fbmon saves the gateway (`router`), the first public traceroute hop (`isp`) and
`1.1.1.1`, `8.8.8.8` (`internet`), like the disks watch list (ADR 005). The route and
neighbours come from `/host/proc/1/net/{route,arp}` (the host's namespace), only on the
default route's interface (not Docker bridges). As built (M10 step 1): the Network page
runs the traceroute on "Find ISP hop" (`POST /api/network/discover`); `GET
/api/network` lists targets with their newest round, and suggestions. Neighbour-table devices are suggestions only: phones and
laptops sleep and drop pings, so pick always-on devices.

**Network page.** Like the Disks page: target, name, layer, via, watched, current
state (up / down since …), last RTT; add by address or host name; suggestions from
discovery. Saved in `fbmon.yaml` (`modules.ping.targets`).

**Storage.** A raw point costs about 47 bytes (measured, k3s-1): 10 targets at 1 s
with RTT and loss ≈ 80 MB a day. Outage events and 1-minute rollups are small and kept
for a year; on an SD card set `raw_retention_days: 3`.

## 6. Data model (SQLite)

All timestamps: `INTEGER` epoch ms UTC. Every module table has `ts`, `run_id`
(nullable), `incident_id` (nullable) and an index on `ts`.

### 6.1 Generic time series (used by most modules and all charts)

```sql
CREATE TABLE metric (
  id      INTEGER PRIMARY KEY,
  module  TEXT NOT NULL,
  name    TEXT NOT NULL,          -- e.g. "disk.f_await_ms"
  labels  TEXT NOT NULL DEFAULT '{}', -- JSON, e.g. {"dev":"sdd"}
  unit    TEXT,
  UNIQUE(module, name, labels)
);
CREATE TABLE point (              -- raw samples
  metric_id INTEGER NOT NULL,
  ts        INTEGER NOT NULL,
  value     REAL NOT NULL
);
CREATE INDEX point_metric_ts ON point(metric_id, ts);
CREATE TABLE point_1m (           -- rollups
  metric_id INTEGER NOT NULL, ts INTEGER NOT NULL,
  min REAL, avg REAL, max REAL, cnt INTEGER,
  PRIMARY KEY(metric_id, ts)
) WITHOUT ROWID;
```

### 6.2 Core tables

```sql
CREATE TABLE run (id INTEGER PRIMARY KEY, name TEXT, notes TEXT,
  started_at INTEGER, ended_at INTEGER, profile TEXT, keep INTEGER DEFAULT 0);
CREATE TABLE mark (id INTEGER PRIMARY KEY, ts INTEGER, note TEXT, source TEXT, run_id INTEGER);
CREATE TABLE incident (id INTEGER PRIMARY KEY, opened_at INTEGER, closed_at INTEGER,
  triggers TEXT /*JSON*/, summary TEXT, run_id INTEGER);
CREATE TABLE module_state (name TEXT PRIMARY KEY, enabled INTEGER,
  available INTEGER, reason TEXT, last_ok INTEGER, last_error TEXT);
CREATE TABLE report (id INTEGER PRIMARY KEY, created_at INTEGER,
  range_from INTEGER, range_to INTEGER, run_id INTEGER, path TEXT, verdicts TEXT);
```

### 6.3 Module event tables (examples; each module owns its migrations)

- `fb_statement(ts, att_id, tra_id, user, ip, process, state, duration_ms, sql, plan)`
- `fb_transaction(ts, tra_id, att_id, user, ip, age_s, isolation, lock_timeout, read_only)`
- `fb_attachment(ts, att_id, user, ip, process, auth, connected_s, state)`
- `fb_trace_event(ts, event, failed, att_id, tra_id, user, ip, process, duration_ms, reads, writes, fetches, marks, records, object, sql, plan, params, error)`:
  an `ERROR AT` block is stored on the failed statement it belongs to
- `fb_lock_pending(ts, owner_id, owner_type, pid, thread_id, flags, requests, pending)`
- `fb_lock_dump(ts, incident_id, text)`
- `fb_log(ts, message, severity)`
- `net_stall(ts, client_ip, client_port, server_port, kind /*server|client*/, duration_ms, bytes_before, bytes_after)`
- `net_hist_1m(ts, client_ip, server_port, b0..b9, count, sum_ms, max_ms, retrans)`
- `tcp_conn(ts, client_ip, client_port, server_port, rtt_ms, rttvar_ms, retrans, unacked, sendq, recvq, state)`
- `zfs_txg(ts, pool, txg, ndirty, nwritten, otime_ms, qtime_ms, wtime_ms, stime_ms)`
- `smart_snapshot(ts, dev, state, model, family, smr, smr_reason, rotation, temp, poh, load_cycles, load_cycles_h, realloc, pending, crc, apm, alert, message)`
- `truenas_job(ts_start, ts_end, job_id, method, description, state, progress, heavy)`
- `config_change(ts, module, key, old, new)`
- `fb_probe_slow(ts, step, ms, threshold_ms, error)`: fb-probe steps over
  `probe_commit_ms` / `probe_connect_ms`, and failed probes

## 7. Report engine

### 7.1 Inputs

A time range (run, incident, or custom). Reads every module's tables and metrics
in the range and evaluates all rules (ADR 003: rules and sections live in
`internal/report`).

### 7.2 Rule interface

```go
type Rule struct {
    ID, Title  string
    Applies    func(ctx, incident or range) bool
    Evaluate   func(ctx, window) (Verdict, Evidence) // confidence 0..1
}
```

Each verdict lists **evidence lines** with module, metric, value, threshold, and
links to the time window.

### 7.3 Initial rules

| ID | Verdict | Evidence pattern |
|---|---|---|
| R1 | **Disk sync bottleneck** | server response stall ≥ trigger AND (no running statement OR long commit in trace) AND (fsync-probe p95 > 50 ms OR disk f_await > 100 ms OR PSI io full > 10 % OR probe commit slow) |
| R2 | **Lock wait** | lock pending > 0 or blocks rate up during stall; statement long with low fetches; names blocker = oldest transaction from another client |
| R3 | **Slow query** | trace statement ≥ threshold with high reads/fetches; plan contains `NATURAL` on large table → missing index hint |
| R4 | **Client-side delay** | long client think time while server responded fast; no server stall |
| R5 | **Network problem** | retransmits rising, ping loss/RTT spike to that client |
| R6 | **CPU / memory pressure** | PSI cpu/memory full high, cgroup throttling, swap activity |
| R7 | **Long-running transaction** | transaction age > 1 h; OAT gap growing; backouts/purges high |
| R8 | **ZFS stall** | txg sync time > 5 s overlapping the stall |
| R9 | **Background job overlap** | scrub/resilver/snapshot/replication running during the stall |
| R10 | **Event channel missing** | client has 3050 connection but no 8100 connection |
| R11 | **Config risk** | forced writes off, SMR disks under DB dataset, high load cycles |
| R12 | **Pool health** | pool device not ONLINE, read/write/checksum errors, slow I/Os (zpool status) |
| R13 | **Link saturated** | a physical network interface at ≥ 90 % of its link speed |
| R14 | **Network path** (ADR 007) | the first failing part of the path, from outages and checks: this machine's link down; a `lan` device and everything `via` it down; router down (all layers behind it down too; "restart or power loss likely" when all vanished together for 30 s–5 min); ISP line (router up, `isp` down); upstream (`isp` up, `internet` down); DNS (pings up, names fail through every server, or only through the router); one site (connect fails, the rest is up) |

Rules whose modules are disabled report "not evaluated (module X not available)".

### 7.4 Privacy level of reports (v1: summary only)

Reports must be shareable (e.g. uploaded for AI analysis) without exposing patient
data. Setting `report.sql_detail` (config; the "Generate report" form offers a choice once a second level exists):

| Value | What goes into the report | Status |
|---|---|---|
| `none` (**default, v1**) | No SQL text, no plans, no parameters. Statements are identified by **statement kind** (SELECT / INSERT / UPDATE / DELETE / EXECUTE PROCEDURE / EXECUTE BLOCK / COMMIT …), the **object name** only for procedures/triggers (e.g. `EXECUTE PROCEDURE GET_MAX_EXAM_CHANGE_ID`), and a **stable fingerprint** (hash of the normalized SQL) so the same statement can be followed across incidents. Plus durations, counts, reads/writes/fetches. | build in v1 |
| `normalized` | SQL text with all literals replaced by `?`, plans included. | later |
| `full` | Raw SQL text and plans as captured. Never parameters. | later |

Rules:

- The **web UI** always shows what is stored locally (full SQL as captured), because
  it stays on the LAN. Only the exported report is reduced.
- `ai/data/*.csv` exports follow the same level: with `none`, SQL/plan columns are
  replaced by `stmt_kind`, `stmt_object`, `stmt_fingerprint`.
- Full lock dumps and full MON$ snapshots are **not** included with `none`; the
  report contains their summaries (counts, pending owners, oldest transactions per
  client IP, durations).
- Client IPs and process names stay in the report (needed for analysis). Optional
  setting `report.anonymize_clients: true` maps IPs to `PC-1`, `PC-2`, … (mapping
  kept only locally).
- The report header states the privacy level used.

### 7.5 Outputs

Generated into `/data/reports/<timestamp>-<name>/` and downloadable as a ZIP:

- `report.html` — human-readable, self-contained (inline CSS/charts as SVG),
  print-friendly CSS so the browser's "Save as PDF" gives a clean PDF.
  Sections: summary verdict · system & config · incidents (each with timeline
  mini-chart and evidence table) · top slow statements/commits · disk & ZFS ·
  network per client · Firebird transactions/locks/log · module availability.
- `report.pdf` — optional later milestone (pure-Go PDF library, e.g. `go-pdf/fpdf`);
  until then use print-to-PDF.
- `ai/summary.md` — compact, structured text for AI analysis: system facts,
  per-incident evidence, verdicts, percentiles. Written to be pasted or uploaded.
- `ai/summary.json` — same as structured JSON.
- `ai/data/*.csv` — raw rows of every module table and metric points in range
  (incident windows ±2 min at full detail; rest as 1-min rollups).
- `ai/README.md` — what each file contains, column meanings, units.

### 7.6 How the engine works (as built, M7)

- **Windows.** A report evaluates every rule on its whole range and on each incident
  in it (the incident ± 30 s). Each rule's verdict in the report is the one from the
  window where it was most sure (an incident wins a tie). An incident report covers
  the incident ± 2 min, like its detail page.
- **Verdicts** have a status (fired, not fired, not evaluated), a confidence 0–1, a
  summary, evidence lines (module, metric, value, threshold, time) and a next-step
  hint. A rule whose modules wrote no data in the range is "not evaluated (module X
  not available)"; with some of them missing it runs on the rest and lists them.
- **Top verdict:** the most confident fired **cause** (R1–R9, R14) of at least 40 %.
  R10–R13 are **findings** (risks to fix that do not explain a hang by
  themselves) and never become the top verdict. Otherwise: "No clear cause found".
- **Rule details** (thresholds in `internal/report/rules.go`):
  - R1 needs a symptom (server response or fb-probe commit over its incident trigger,
    or an application commit in the trace over 1 s) and counts disk signals: fb-probe's
    own commit slow, trace commits > 1 s, fsync-probe p95 > 50 ms, disk f_await or
    w_await > 100 ms, PSI io full > 10 %. Lock waits without a slow probe commit lower it.
  - R2: lock owners waiting (2+ samples is stronger), statements failed on lock
    conflicts or deadlocks. It names the transaction that held the lock (from the
    conflict error's "concurrent transaction number") with its client, else the
    oldest client transaction (R2 and R7 skip the engine's own and read-only
    read-committed transactions, which hold nothing back).
  - R3: the slowest traced statements by fingerprint. Many fetches per second (or
    reads) with a full table scan in the plan is a likely missing index; a slow
    statement that did little work is a victim (25 %), not a cause.
  - R4 judges only windows with an incident or a mark (think time is kept only there):
    a long client think time while the server answered fast. Connections whose pauses
    are all the same length (2+ within 3 % or 250 ms) are pollers (fbmon itself, a
    monitoring tool, a timer) and are left out.
  - R5 needs sustained signals (2+ samples): ping RTT > 50 ms, ping loss, TCP RTT
    > 50 ms, retransmits. One spike (a container starting) is ignored. Ping loss counts
    only while the client had one TCP connection open across the sample (tcp-stats): a
    client that left, or an address that short-lived clients reuse, answers no pings.
    Ping loss alone, with no TCP symptom (slow round trips, retransmits), does not
    count: ICMP may be filtered or rate-limited, and the application did not suffer.
  - R6: PSI cpu some p95 > 50 %, PSI memory full p95 > 5 %, steal p95 > 10 %, swap
    growth > 100 MiB; per container (cgroup): throttled p95 > 10 %, memory > 95 % of
    its limit, an OOM kill.
  - R7: oldest transaction > 1 h; or > 10 min while the gap (Next − OAT) grew by
    1000+; backouts/purges add to it.
  - R8: a txg whose sync overlapped the window took > 5 s and a symptom (server
    response stall, slow fb-probe or application commit) fell within its sync ± 1 min,
    or the window is an incident: 85 %; > 5 s otherwise 60 %; 2–5 s 45 %. Without any
    symptom it does not fire ("nobody waited"). A heavy job on that pool (a scan of it,
    or a job not tied to one pool) is named: "It happened during scrub of pool X (R9)".
  - R9: a heavy TrueNAS job (`heavy` in `truenas_job`) overlapped the window and
    requests waited (a symptom or an incident): 60 % for a scrub or resilver, 50 %
    otherwise, +15 % with I/O evidence (PSI io full, disk w_await). A txg > 5 s on a pool
    the job loads makes it 90 %: the job is the cause behind R8's stall, so R9 ranks
    first.
  - R10 compares the clients on the main and event ports of tcp-stats.
  - R11: forced writes off (70 %); an SMR disk (newest SMART reading) that was
    written in the range (65 %) or only present (45 %); more than 20 load cycles an
    hour (50 %). The parts add up in the summary; the confidence is the highest.
  - R12 (newest `zfs_vdev` row per device up to the end of the range, pools seen in
    the range): a device not ONLINE 90 %; errors that grew in the range 80 %; older
    errors or slow I/Os 60 %. The last scrub's result is evidence.
  - R13: `nic.util_pct` over 90 % in 2+ samples: 50 % + 30 % × the share of busy
    samples; says whether the link was receiving or sending.
  - R14 (`net_outage` rows of targets with a layer; the targets with ping data in the
    range are the contrast): outages within 15 s of each other are one failure. The
    first failing part wins: router down with everything behind it 85 % (70 % "router,
    or this machine's own link" when no `lan` target answered; "restart or power loss
    likely" when it lasted 30 s–5 min); `isp` down with `internet` 85 % (60 % with no
    router target); all `internet` down 80 % (60 % with no `isp` target); a `lan`
    device 75 %, named with the devices `via` it. A target that stops answering while
    the ones behind it answer (the router or ISP hop limiting pings, one public
    address) is 30 %, not a cause. The longest most confident failure is the summary;
    the others are evidence. With net-path: an outage while this machine's
    `link.up` was 0 is "this machine's link" (90 %, also without outages); names
    failing through every DNS server for 2+ rounds while an address could be
    connected is DNS (75 %), only through the router (`gateway`) 70 %; one connect
    target failing 2+ rounds while another connects is one site (30 %). DNS and
    sites are not judged during an outage or link loss.
  - R8 also shows the write throttle (`zfs.tx_over_max_s`, else `zfs.tx_delayed_s`)
    as evidence.
- **CSV export with `none`:** `sql` becomes `stmt_kind`, `stmt_object`,
  `stmt_fingerprint`; `plan` and `params` are dropped; quoted values in errors and log
  messages become `'?'` and constraint key values `(?)`. The MON$ snapshot tables and
  the lock dumps are replaced by `mon_transactions_summary.csv` and
  `mon_statements_summary.csv`. Metrics: `metrics_1m.csv` (per minute for the range)
  and `metrics_incident_N.csv` (raw points, incident ± 2 min). Times are UTC ISO 8601.
- **Anonymization** replaces every client address in all text with PC-1, PC-2, …
  (numbered in address order); the mapping is `client-map.local.json` in the report
  directory and never in the ZIP.
- **API:** `POST /api/reports` `{scope: run|incident|range, run_id, incident_id,
  from, to, name, anonymize}` builds a report (one at a time); `GET /api/reports`,
  `GET /api/reports/{id}/html`, `GET /api/reports/{id}/zip`, `DELETE
  /api/reports/{id}`; `GET /api/incidents/{id}/verdicts` evaluates one incident for
  its detail page. Reports are written to `reports/` next to the database.
- **Tests:** each rule has a unit test on synthetic data, and each fault scenario of
  §12 is recorded from the test environment into `testdata/report/*.json.gz` with the
  top verdict it must give (`TestRecordedScenarios`; recording: `TestRecordFixture`).

## 8. Configuration (`/config/fbmon.yaml`)

```yaml
server:
  listen: "0.0.0.0:8080"
  timezone: "Europe/Budapest"
storage:
  path: /data/fbmon.db
  raw_retention_days: 14
  rollup_retention_days: 365
report:
  sql_detail: none            # none (v1) | normalized | full (later)
  anonymize_clients: false    # true = IPs shown as PC-1, PC-2 ...
incidents:
  burst_minutes: 10
  mark_keyword: hang
  thresholds:
    net_server_response_ms: 3000
    probe_commit_ms: 2000
    probe_connect_ms: 2000
    fsync_ms: 500
    statement_running_s: 10
docker:
  socket: /var/run/docker.sock
host:
  proc: /host/proc
  sys: /host/sys
disks:                 # ADR 005: disks by stable ID; edit on the Disks page
  dev_dir: /host/dev   # the host's /dev, read-only
  # watch:             # saved at the first start: every disk found
  #   - { id: ata-ST8000VX0022-2EJ112_ZA19XXXX, name: "db pool 1" }
modules:
  host:          { enabled: true,  light: 30s, detailed: 5s }
  disks:         { enabled: true,  light: 30s, detailed: 2s, include: "^(sd|nvme|zd)" }
  cgroup:        { enabled: true,  light: 60s, detailed: 5s }   # containers: [names] (default: all running)
  zfs:           { enabled: true,  light: 30s, detailed: 5s }   # slow_txg_ms: 2000 (log threshold)
  smart:         { enabled: true,  light: 1h,  detailed: 1h }   # smartctl; which disks: disks.watch (ADR 005)
  # url or the variable named by url_env (default TRUENAS_URL); tls_verify defaults to
  # true except for localhost (TrueNAS's own self-signed certificate)
  truenas-jobs:  { enabled: false, light: 60s, detailed: 15s, url: "https://localhost", api_key_env: TRUENAS_API_KEY }
  fsync-probe:   { enabled: true,  light: 30s, detailed: 5s, dir: /probe, count: 5 }
  net-latency:   { enabled: true,  interface: auto, ports: [3050, 8100], stall_ms: 1000, client_gap_ms: 5000 }
  tcp-stats:     { enabled: true,  light: 30s, detailed: 5s, ports: [3050, 8100], rtt_ms: 50 }
  ping:          { enabled: true,  light: 30s, detailed: 5s, targets: [], auto_clients: true, count: 3, max_targets: 64, discover: false, down_after: 3, up_after: 2 }
  # targets: "10.0.0.5" or { addr: 192.168.1.1, name: router, layer: router, via: "" } (ADR 007);
  # edited on the Network page. discover: true fills an empty list at the first start.
  # down_after / up_after: lost rounds in a row for an outage, answered rounds to end it.
  net-path:      { enabled: false, light: 10s, detailed: 5s, trace_every: 10m, connect: ["1.1.1.1:443", "www.google.com:443"], dns: { names: [example.com, cloudflare.com], servers: [gateway, 1.1.1.1] } }
  fb-header:     { enabled: true,  light: 30s, detailed: 5s }
  fb-mon:        { enabled: true,  light: 30s, detailed: 5s, sql_max_len: 2000 }
  fb-probe:      { enabled: true,  light: 30s, detailed: 5s, db_path: /Optopol/fbmon_probe.fdb }
  fb-trace:      { enabled: true,  threshold_light_ms: 1000, threshold_detailed_ms: 200, commit_threshold_ms: 100, db_pattern: "%perimeter%", log_params: false, instance: main }
  fb-locks:      { enabled: true,  light: 60s, detailed: 5s }
  fb-log:        { enabled: true,  light: 60s, detailed: 10s, path: /opt/firebird/firebird.log, timezone: UTC }   # optional mount_path: read a bind mount instead of docker exec
firebird:
  container: ix-firebird-504-firebird-504-1
  host: 127.0.0.1
  port: 3050
  database: /Optopol/perimeter.fdb
  user: SYSDBA
  password_env: FB_PASSWORD
  bin: /opt/firebird/bin
  # optional: role: <ROLE>; wire_crypt: enabled | disabled | required (default enabled);
  # auth_plugin: Srp256 | Srp | Legacy_Auth (default Srp256)
```

## 9. Web UI

Single-page app, dark/light theme, English. Top bar: current profile
(light/detailed), active run, **Mark** button (note field), **Start/Stop run**.

| Page | Content |
|---|---|
| **Dashboard** | Live tiles: max server response (1 min), probe commit, fsync p95, disk f_await worst device, PSI io, open transactions & oldest age, gap, lock pending, connected clients (3050/8100 per IP). Red when over threshold. Last 10 incidents. |
| **Timeline** | Time-range picker (last 15 m / 1 h / 24 h / run / custom). Stacked uPlot charts with shared cursor: response time, probe commit/fsync, disk f_await/util per device, PSI, tps & gap, lock rates, network RTT/retrans. Marks and incidents drawn as vertical lines/bands; click → detail drawer. Chart set configurable. |
| **Events** | Tabs: incidents · marks · slow statements · trace events · transactions · attachments · network stalls · TCP connections · ZFS txg · SMART · TrueNAS jobs · firebird.log · config changes. Tabulator tables: global search, column filters, sort, column chooser, CSV export, "show on timeline". |
| **Incidents** | List of incidents in a range (open ones marked), each linking to its detail page. The top bar shows the open incident. |
| **Incident detail** | Everything ±2 min around one incident: triggers, every module's event rows (MON$ snapshots, lock dump, stalls, trace, …) and every metric chart with the incident shaded. The rule engine's verdict with its evidence, and a "Generate report" button. |
| **Runs** | List, start/stop, rename, notes, keep flag, compare two runs (side-by-side percentiles). |
| **Reports** | Generate for run/incident/range (optional name, anonymize clients); list with the top verdict; open HTML; download ZIP; delete. |
| **Network** | Network watch targets (ADR 007): name, layer, via, watched, up/down since, last RTT; suggestions from the gateway, traceroute and neighbour table. Saved to YAML. |
| **Modules** | Each module: enabled toggle, available/unavailable + reason, last collect time, last error, intervals. Changes saved to YAML and applied live. |
| **Settings** | Incident thresholds (0 = off), burst window, mark keyword, retention (saved to YAML, comments kept, applied live: thresholds from the next event or cycle, retention at the next nightly cleanup); Firebird connection test; Docker test (socket, running containers, `firebird.container`); database size, free pages, WAL, disk free, auto_vacuum, **Compact database** button (§4.4). API: `GET/PUT /api/settings`, `POST /api/docker/test`, `POST /api/store/compact`. |
| **/mark** | Minimal page for bookmarks on client PCs. |

## 10. Safety rules (must hold)

1. **Never write to the monitored application database.** Only `SELECT` on
   `MON$*`/`RDB$*` in read-only transactions. No `gfix`, no sweep, no DDL.
2. Writes only into the probe database and the fsync probe file.
3. Trace: one session max, threshold-limited, `log_params` off by default
   (parameters may contain patient data), stopped on exit.
4. No packet payloads stored or logged.
5. Docker socket used only for: list/inspect containers, `exec` of
   `fb_lock_print`, `tail`, `cat firebird.conf`. Nothing else.
   `/dev/zfs` used only by `zpool status` (ADR 004). No other zpool/zfs command.
6. Every module must degrade gracefully (unavailable ≠ crash).
7. Collection must not hurt the system: per-module time budget; skip a cycle if
   the previous one is still running; log a warning.
8. Network watch (ADR 007) sends only: ICMP echo to the configured targets, one
   TTL-limited traceroute every `trace_every` and after an outage, DNS queries for the
   configured names, and TCP connects closed without data. **No scanning** of address
   ranges or ports; devices are suggested from the host's existing neighbour table.
   MAC addresses never leave the machine (not in report ZIPs).

## 11. Deployment — docker-compose examples

All examples live in `deploy/examples/` as ready-to-edit files. Each one lists
which modules work with the permissions it grants.

### 11.0 What each permission is for

| Permission / mount | Needed by | Without it |
|---|---|---|
| `network_mode: host` | net-latency, ping, net-path, reaching Firebird on `127.0.0.1:3050` | no sniffer/ping; Firebird must be reached by IP or a shared Docker network |
| `cap NET_RAW` | net-latency (AF_PACKET), ping (ICMP), net-path traceroute | net-latency unavailable; ping only if the kernel allows unprivileged ICMP; no traceroute (no `isp` hops) |
| `pid: host` + `cap SYS_ADMIN, NET_ADMIN` | tcp-stats (enter Firebird container netns), net-latency `interface: auto` (find the container's veth) | tcp-stats falls back to `/host/proc/<pid>/net/tcp` (no RTT/retransmits); net-latency captures on the bridge (no container-to-container traffic) |
| `/proc:/host/proc:ro` | host, disks, zfs, tcp-stats fallback | those modules unavailable |
| `/sys:/host/sys:ro` | disks (device info), cgroup | no device names/models, no cgroup |
| `docker.sock:ro` | fb-locks, fb-log (exec), firebird.conf watch, cgroup names, tcp-stats PID lookup, net-latency `interface: auto` | those modules unavailable; net-latency needs an explicit interface |
| `/dev:/host/dev:ro` + `device_cgroup_rules: ["b *:* r"]` + `cap SYS_RAWIO` (or `privileged`) | smart, disk IDs (ADR 005) | smart unavailable; disks named by sdX (`dev-<sdX>` IDs) |
| `devices: /dev/zfs` (read-write: libzfs opens it so) | zfs pool health (`zpool status`), rule R12 | no per-device errors or scrub results; txgs, ARC and throttle still work |
| `/probe` (rw, same dataset as the DB) | fsync-probe | fsync-probe unavailable |
| `TRUENAS_API_KEY` | truenas-jobs | truenas-jobs unavailable |

### 11.1 TrueNAS SCALE — full (Firebird app + ZFS) — the production case

Install as **Apps → Discover → Custom App → Install via YAML**.

```yaml
# deploy/examples/truenas-full.yml
services:
  fbmon:
    image: fbmon:latest              # built with Claude CLI, pushed to your registry or loaded with docker load
    container_name: fbmon
    network_mode: host
    pid: host
    cap_add: [NET_RAW, NET_ADMIN, SYS_ADMIN, SYS_RAWIO]
    device_cgroup_rules:              # disks and smart: read any block device (ADR 005), no write
      - "b *:* r"
    devices:
      - /dev/zfs:/dev/zfs               # for zfs pool health: fbmon only runs `zpool status` (ADR 004)
    # privileged: true                # simpler alternative to cap_add + device rules
    environment:
      TZ: Europe/Budapest
      FB_PASSWORD: masterkey
      TRUENAS_API_KEY: ""             # optional, for truenas-jobs: Settings → API Keys in TrueNAS
    volumes:
      - /mnt/<pool>/fbmon/config:/config
      - /mnt/<pool>/fbmon/data:/data
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
      - /dev:/host/dev:ro             # the disks by ID (/dev/disk/by-id); a disk added or removed needs no change here
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - /mnt/.ix-apps/app_mounts/firebird-504/data:/probe   # SAME dataset as the Firebird DB
    restart: unless-stopped
```

Matching `fbmon.yaml` excerpt:

```yaml
firebird:
  container: ix-firebird-504-firebird-504-1
  host: 127.0.0.1
  port: 3050
  database: /Optopol/perimeter.fdb
modules:
  net-latency: { enabled: true, interface: auto, ports: [3050, 8100] }   # or the bridge, e.g. br-2b3c3d4a8a99
  fsync-probe: { enabled: true, dir: /probe }
  fb-probe:    { enabled: true, db_path: /Optopol/fbmon_probe.fdb }
  truenas-jobs: { enabled: true }   # url https://localhost (host network); key from TRUENAS_API_KEY
```

Modules available: all.

### 11.2 Generic Linux host — Firebird in Docker, no ZFS

```yaml
# deploy/examples/linux-firebird.yml
services:
  fbmon:
    image: fbmon:latest
    container_name: fbmon
    network_mode: host
    pid: host
    cap_add: [NET_RAW, NET_ADMIN, SYS_ADMIN]
    environment:
      TZ: Europe/Budapest
      FB_PASSWORD: ${FB_PASSWORD}
    volumes:
      - ./config:/config
      - ./data:/data
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - /srv/firebird/db:/probe           # host folder that holds the .fdb files
    restart: unless-stopped
```

Modules unavailable: zfs, truenas-jobs, smart (no device access). Everything else works.

### 11.3 Generic Linux host — no Firebird (system bottlenecks only)

For any server: disks, PSI, containers, network, ping.

```yaml
# deploy/examples/linux-system-only.yml
services:
  fbmon:
    image: fbmon:latest
    container_name: fbmon
    network_mode: host
    cap_add: [NET_RAW]
    environment:
      TZ: Europe/Budapest
    volumes:
      - ./config:/config
      - ./data:/data
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
      - /var/run/docker.sock:/var/run/docker.sock:ro   # optional: container names for cgroup
      - /srv/appdata:/probe                             # optional: fsync-probe on the app's disk
    restart: unless-stopped
```

```yaml
# fbmon.yaml excerpt: no firebird section; set ports of the app you care about
modules:
  net-latency: { enabled: true, interface: "eth0", ports: [3306, 5432, 443] }
```

Modules available: host, disks, cgroup, fsync-probe, net-latency, ping
(+ zfs if the host has ZFS). fb-* show "not available: no firebird configured".

### 11.4 Minimal / restricted — no host network, no Docker socket

When you cannot grant privileges (e.g. shared host). Uses a shared Docker network
to reach Firebird by container name.

```yaml
# deploy/examples/minimal.yml
services:
  fbmon:
    image: fbmon:latest
    container_name: fbmon
    ports:
      - "8080:8080"
    environment:
      TZ: Europe/Budapest
      FB_PASSWORD: ${FB_PASSWORD}
    volumes:
      - ./config:/config
      - ./data:/data
      - /proc:/host/proc:ro
    networks: [fbnet]
    restart: unless-stopped
networks:
  fbnet:
    external: true        # the network the Firebird container is attached to
```

```yaml
firebird:
  host: firebird          # container name on fbnet
  port: 3050
```

Modules available: host, disks (no device names), fb-header, fb-mon, fb-probe,
fb-trace (Services API, ADR 002).
Unavailable: fb-locks, fb-log, net-latency, tcp-stats, ping, cgroup, smart,
fsync-probe.

### 11.5 Development — Firebird 5 + fbmon + load generator + fault injection

```yaml
# deploy/docker-compose.dev.yml
services:
  firebird:
    image: firebirdsql/firebird:5
    container_name: fb-dev
    ports: ["3050:3050", "8100:8100"]
    environment:
      FIREBIRD_ROOT_PASSWORD: masterkey
      FIREBIRD_DATABASE: test.fdb
      FIREBIRD_CONF_RemoteAuxPort: 8100
      FIREBIRD_CONF_AuthServer: Srp256, Srp, Legacy_Auth
      FIREBIRD_CONF_UserManager: Srp, Legacy_UserManager
      FIREBIRD_CONF_WireCrypt: Enabled
    volumes:
      - ./dev/fbdata:/var/lib/firebird/data
    # slow-disk scenario (make scenario S=slowdisk) recreates this service with:
    # blkio_config:
    #   device_write_iops: [{ path: /dev/<disk>, rate: 20 }]

  fbmon:
    build: { context: .., dockerfile: deploy/Dockerfile }
    container_name: fbmon-dev
    network_mode: host
    pid: host
    cap_add: [NET_RAW, NET_ADMIN, SYS_ADMIN]
    environment:
      TZ: Europe/Budapest
      FB_PASSWORD: masterkey
    volumes:
      - ./dev/config:/config
      - ./dev/data:/data
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - ./dev/fbdata:/probe
    depends_on: [firebird]

  loadgen:
    build: { context: .., dockerfile: tools/loadgen/Dockerfile }
    environment:
      FB_DSN: SYSDBA:masterkey@host.docker.internal:3050//var/lib/firebird/data/test.fdb
      SCENARIO: normal         # normal | lockwait | longtx | noindex
      CLIENTS: 4
    extra_hosts: ["host.docker.internal:host-gateway"]
    depends_on: [firebird]
```

Network fault scenario (`make scenario S=netdelay`) runs on the host:
`tc qdisc add dev lo root netem delay 500ms` (and removes it afterwards).

### 11.6 Building and moving the image to TrueNAS

```bash
# on the build machine (Linux with Claude CLI)
make image                                   # docker build -t fbmon:latest -f deploy/Dockerfile .
docker save fbmon:latest | gzip > fbmon.tar.gz
scp fbmon.tar.gz root@truenas:/mnt/<pool>/fbmon/

# on TrueNAS
docker load < /mnt/<pool>/fbmon/fbmon.tar.gz
# then install the YAML from 11.1 as a Custom App
```

(Alternative: push to a private registry or GHCR and reference it in `image:`.)

As built on TrueNAS SCALE 25.10.8 (2026-12-14, M8 acceptance, no Firebird app on that
NAS): with SSH as root, `docker save fbmon:latest | gzip | ssh root@nas docker load`
loads the image in seconds; a dataset `<pool>/fbmon` (`config`, `data`, `probe`)
holds the rest. The Custom App can be installed from the shell with
`midclt call -j app.create` (`custom_app: true`, `custom_compose_config_string`), the
same as Install via YAML. Keep `TRUENAS_API_KEY` out of the app YAML: create a key for
fbmon (`midclt call api_key.create`) and pass it with `env_file:` from a root-only file
in `config/`. After loading a new image, set the app's `image:` to its version tag and run
`midclt call -j app.update fbmon` with the new `custom_compose_config_string`;
`app.redeploy` alone keeps a pinned tag (README "Upgrade"). fbmon used
21 MB and 0.02 % CPU with host, disks, cgroup, zfs, smart, fsync-probe and truenas-jobs.
24 h soak (M9, 2026-12-14 17:03 to 2026-12-15 17:03, image `fbmon:v0.1.0`): RSS 22.5 → 23.8 MB
(peak 24.3 MB), fds 12, threads 12, CPU 0.02 %; no memory growth.

For a Raspberry Pi (64-bit OS): `make image PLATFORM=linux/arm64` (ADR 007), tagged
`fbmon:arm64`, then `docker save` / `docker load` as above and
`docker tag fbmon:arm64 fbmon:latest` on the Pi. Go cross-compiles on the build machine;
the runtime's `apk add` runs as arm64, so an x86 build machine needs binfmt/qemu
(`qemu-user-static`); `make image` says so when it is missing. Building on the Pi itself
also works (`make image`).

As built on a Raspberry Pi 3 Model B (2026-12-14, Raspberry Pi OS Lite 64-bit, Debian 13, 1 GB
RAM): Debian's `docker.io docker-buildx docker-compose make` packages are enough (buildx
for the Dockerfile's BuildKit platform arguments); `make image` on the Pi takes about
9 minutes and gives `fbmon:latest` (42 MB), so no tag step is needed. Raspberry Pi OS
boots with `cgroup_disable=memory`, so `docker stats` shows 0 B memory; read the RSS
with `ps -C fbmon -o rss`. Imager may set up Wi-Fi: turn it off for a wired watch
(`nmcli radio wifi off` and `connection.autoconnect no` on the Wi-Fi connection), or
the second default route hides a cable fault.

`make image` also tags the image `fbmon:<version>` (ADR 008, e.g. `fbmon:v0.1.0`):
save and load that tag too, and keep the previous one on the NAS to go back to it.
A copy without `.git` (`git archive`) needs `make image VERSION=v0.1.0`.

### 11.7 Network watch — home or office network (ADR 007)

On an always-on, wired Linux machine (PC, NAS or Raspberry Pi) in the network.

```yaml
# deploy/examples/network-watch.yml
services:
  fbmon:
    image: fbmon:latest
    container_name: fbmon
    network_mode: host
    cap_add: [NET_RAW]
    environment:
      TZ: Europe/Budapest
    volumes:
      - ./config:/config
      - ./data:/data
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
    restart: unless-stopped
```

```yaml
# network-watch.fbmon.yaml excerpt
storage:
  raw_retention_days: 7          # 3 on an SD card
modules:
  host:      { enabled: true }
  ping:      { enabled: true, light: 2s, detailed: 1s, count: 1, auto_clients: false, discover: true }
  net-path:  { enabled: true }
  # every other module: enabled: false
```

## 12. Testing environment (dev)

`docker-compose.dev.yml`:

- `firebird:5` container with a test DB and the same users/settings as production.
- **load generator** (small Go cmd in `/tools/loadgen`): N clients doing
  insert+commit, selects, long transactions, and a lock-conflict scenario
  (two clients updating the same row, WAIT).
- **fault injection** to verify the rules:
  - slow disk: run the dev Firebird container with
    `--device-write-iops`/`--device-write-bps` limits (or `dm-delay`) → R1;
  - network delay/loss: `tc qdisc add dev <if> root netem delay 500ms loss 2%` → R5;
  - lock wait: loadgen scenario → R2;
  - long transaction: loadgen keeps a snapshot transaction open → R7;
  - missing index: query on an unindexed column of a large table → R3;
  - ZFS stall: a throwaway pool on a loop device behind a 400 ms `dm-delay` on
    writes, a hang mark and a 32 MiB fsync write → R8 (`make scenario S=zfsstall`);
  - background job: start a scrub on TrueNAS and mark a hang → R9 (on TrueNAS only).
  - network watch (ADR 007): a test network of containers, fbmon → "router" (an
    alpine container forwarding and serving DNS) → "isp" → "internet" stand-in;
    `make scenario S=routerdown|ispdown|dnsdown|lanbox` pauses or breaks one of them
    → R14 names that part.
    As built: `make netlab-up` (`deploy/netlab/`) starts `lab-router` (192.168.77.1 /
    100.64.77.2, dnsmasq forwarding), `lab-isp` (100.64.77.1 / 198.51.100.1),
    `lab-internet` (198.51.100.10: DNS for example.com, TCP 443), `lab-lanbox`
    (192.168.77.5) and `lab-fbmon` (192.168.77.20, UI on 127.0.0.1:18090) with the
    network watch setup. Each container replaces Docker's default route with the
    lab's, so nothing leaves the lab; the networks are not `internal` because
    Docker's isolation rules drop routed traffic on hosts with br_netfilter.
    routerdown pauses the router 60 s ("restart or power loss likely"), ispdown the
    ISP box 90 s, dnsdown stops the internet's DNS server 90 s, lanbox pauses the LAN
    device 90 s; each wants R14 as the top verdict and its part named.
- Each rule needs one automated test using recorded fixture data and one manual
  scenario above.

## 13. Open points to verify during build

- `nakagami/firebirdsql` with Firebird 5: Srp256 + wire encryption, MON$ timestamp
  WITH TIME ZONE types, and whether Services API trace is supported.
- AF_PACKET capture in host network mode on TrueNAS (interface naming of the Docker
  bridge; ensure no double counting).
- `/host/proc/spl/kstat/zfs/*/txgs` availability and format on current TrueNAS.
  Checked on OpenZFS 2.3 (Debian 13): columns found by name; `birth` is
  `CLOCK_MONOTONIC_RAW` ns. Checked on TrueNAS SCALE 25.10.8 (2026-12-14): same
  format, read per pool (boot-pool and the data pool).
- smartctl access from the container without `privileged`: works with SYS_RAWIO, the
  host's `/dev` read-only and a `b *:* r` device rule (`-d sat`; smartctl cannot guess
  the type outside `/dev`), checked on Debian 13 and on TrueNAS SCALE 25.10.8, also for
  a disk behind a USB bridge.
- TrueNAS API: websocket JSON-RPC method names on the installed version. Checked on
  25.10.8: `/api/current` with `auth.login_with_api_key`, jobs and pool scans read.
- Network watch (ADR 007): traceroute from the container with only CAP_NET_RAW
  (raw ICMP socket for TTL-exceeded replies); home routers that rate-limit or drop
  TTL-exceeded or echo replies (the `isp` hop may stay unknown); arm64 image on a
  Raspberry Pi 4/5. Checked on a Raspberry Pi 3 Model B (2026-12-14, §11.6): traceroute works
  with CAP_NET_RAW only (7 hops to 1.1.1.1); discovery skips a private second router
  (10.1.201.1) and takes the first public hop as `isp`; unplugging the cable for 3m20s
  gave one incident and R14 "This machine's own network link was down" at 90 %; after
  33 minutes fbmon used 27 MB RSS, 1.3 % CPU and 5.6 MB of data.
