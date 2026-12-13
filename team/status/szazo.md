# Status: szazo

- **Updated:** 2026-12-13 20:30 on k3s-1
- **Branch:** wip/szazo/m10-net-path
- **Last session note:** team/sessions/2026-12/2026-12-13-szazo-m8-platform.md

## Now (claimed)

- m10-net-path: M10 step 4 (ADR 007): net-path module, R14 link/DNS/site

## Next

1. M10 step 5: `make image PLATFORM=linux/arm64`, `deploy/examples/network-watch.yml` + `network-watch.fbmon.yaml` (SPEC §11.7); then the test network scenarios (`make scenario S=routerdown|ispdown|dnsdown|lanbox`, SPEC §12).
2. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
3. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`) with the new `truenas-full.yml` (`/dev:/host/dev:ro`, `device_cgroup_rules`, `/dev/zfs`); check `b *:* r` and `smartctl -d sat` there (SPEC §13).
4. Later: M7 await weighting; M6 follow-ups; M9.

## Blocked / waiting

- Step 3 needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-13: M10 step 4: net-path module (link, DNS, connect, traceroute every 10 min/after outages), R14 link/DNS/site parts; enabled in the test fbmon. PR #15 (step 3) merged.
- 2026-12-13: M10 step 3: R14 "Network path" (router, ISP line, upstream, LAN branch; pings-only 30 %); incident #16 on k3s-1 gives R14 top. PR #14 (step 2) merged.
- 2026-12-13: M10 step 2: outages per configured ping target (3 lost / 2 answered rounds), `net_outage` table, incident trigger; checked live with 192.0.2.1 (incident #16). PR #13 (step 1) merged.
- 2026-12-13: M10 step 1: Network page, live ping target list with layers, discovery (route, neighbours, traceroute ISP hop: 145.236.238.214 from k3s-1). PR #12 (ADR 007) merged.
- 2026-12-13: PR #11 merged (8dcf176): timeline drew nothing with > 50 charts ticked (API 50-name limit).
