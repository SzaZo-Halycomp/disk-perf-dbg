# 007: Network watch: find where a home or office network breaks

- **Status:** Proposed
- **Date:** 2026-12-13
- **Author:** szazo

## Context

A friend's home network fails now and then ("no internet"), and nobody can say how: it
may be the Wi-Fi, a switch, the router rebooting, the modem or the ISP. The person
there cannot describe the symptoms. fbmon already pings targets, stores time series,
opens incidents and writes reports with verdicts, and the Disks page (ADR 005) shows
how to keep a named, saved watch list. What it lacks for this case:

- targets only in YAML, as bare addresses, with no idea where each sits on the path;
- pings every 5 s at best, 3 echoes a round, so a 1 s cycle does not fit;
- no DNS or connection checks ("no internet" is often DNS);
- outages only as chart dips, easy to miss in a day of data;
- no rule that names the failing part of the path.

fbmon is specified as a Firebird debug tool (SPEC §1), so this widens its scope. The
other option was a separate tool; it would have to copy the store, scheduler,
Timeline, incidents, reports and settings pages, which are most of fbmon.

## Decision

1. **Same product, a second use.** fbmon gets a **network watch** use: one container
   on an always-on, wired Linux machine (a PC or a Raspberry Pi) in the network to
   watch. It is a config, not a mode: `deploy/examples/network-watch.yml` and
   `network-watch.fbmon.yaml` enable only `host`, `ping` and the new `net-path`
   module, with 1–2 s pings. Any module can still be switched on or off on the
   Modules page. No rename now (the name is a separate decision).
2. **Targets with a layer.** Ping targets become `{addr, name, layer, via}`.
   `layer` is where the target sits on the path out: `lan` (a device in the home:
   access point, switch, TV, printer), `router` (the default gateway), `isp` (the
   first hops after the router), `internet` (public addresses). `via` optionally
   names the target a device hangs behind (a TV behind an access point), so the rule
   can blame that box. Plain address strings stay valid (layer unknown).
3. **A Network page**, like the Disks page: tick, name and place targets; saved in
   `fbmon.yaml`. At the first start with no targets, fbmon saves what it can find:
   the default gateway (`router`), the first public hop of a traceroute (`isp`) and
   `1.1.1.1`, `8.8.8.8` (`internet`). Devices from the host's neighbour (ARP) table
   are only **suggested**: phones and laptops sleep and drop pings, so the person
   picks always-on devices.
4. **Fast pings.** `count` may be 1, so a round fits a 1 s interval. The network
   watch config uses `light: 2s, detailed: 1s`, since outages come at random
   times and the light profile runs 24/7.
5. **Outages are events.** The ping module writes a `net_outage` row per target:
   start, end, lost echoes. A target is down after 3 lost rounds in a row and up
   after 2 answered rounds. An outage of a target with a layer is an incident
   trigger (`net_outage`), so each failure gets an incident and a report.
6. **A `net-path` module** (network group) adds what ping cannot see:
   - this machine's own link: carrier, speed, address and default route changes;
   - the path: default gateway, and a traceroute (TTL-limited ICMP) every 10 min and
     after each outage, recording a change of the ISP hops as an event;
   - DNS: resolve a few names through the router and through a public resolver;
   - connect: TCP connect time to a few `host:port` targets (closed at once, no data).
7. **Rule R14 "Network path"** names the first failing part of the path: this
   machine's link, a `lan` device and everything `via` it, the router (with "restart
   or power loss likely" when everything behind it vanished for 30 s–5 min together),
   the ISP line (router answers, `isp` does not), upstream (`isp` answers, `internet`
   does not), DNS (pings answer, names do not resolve) or a single site.
8. **Boundaries** (new safety rule in SPEC §10): only ICMP echo, a TTL-limited
   traceroute at most every 10 min plus after outages, DNS queries for the configured
   names and bare TCP connects. **No scanning**: devices are suggested from the host's
   existing neighbour table, never by probing address ranges. MAC addresses stay
   local; report ZIPs leave them out.
9. **Raspberry Pi**: the image is also built for `linux/arm64`.
10. Wi-Fi signal strength (RSSI, retries) needs fbmon on a Wi-Fi-connected machine;
    left for later (SPEC §5.5).

## Consequences

- The work is milestone M10 (docs/CLAUDE.md), in this order: Network page with layers
  and discovery and 1 s pings; outage events and the incident trigger; R14; DNS and
  connect checks; arm64 image. The first three already answer "Wi-Fi, router or ISP".
- Storage: a raw point costs about 47 bytes (measured on k3s-1), so 10 targets at 1 s
  with RTT and loss is about 80 MB a day, 1.1 GB for the default 14 days. The network
  watch example sets `raw_retention_days: 7`; on an SD card 3 is enough, outages and
  1-minute rollups are kept for a year.
- Firebird-only installs see no change: the new module is off unless enabled, and
  targets without a layer behave as today.
- A test router is needed for R14: a dev scenario with a router container between
  fbmon and an "ISP" container (`make scenario S=routerdown`, `S=ispdown`, `S=dnsdown`).
- Renaming fbmon is a separate decision; nothing here depends on the name.
