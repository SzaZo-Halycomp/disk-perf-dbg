# Status: szazo

- **Updated:** 2026-12-14 14:45 on k3s-1
- **Branch:** wip/szazo/release-0.1.0
- **Last session note:** team/sessions/2026-12/2026-12-14-szazo-m10-wrapup.md

## Now (claimed)

- release-0.1.0: first release (ADR 008): CHANGELOG PR, tag `v0.1.0`, GitHub Release

## Next

1. After the release: rebuild and redeploy the TrueNAS and Pi images as `fbmon:v0.1.0` (Pi: `make image VERSION=v0.1.0`).
2. Watch the HGST in boot-pool (sdc, USB, 276,053 load cycles): fbmon's `smart.load_cycles_per_h` on Truenas-Mohai (alert > 20/h); replace the boot disks with a SATA SSD if it climbs.
3. Optional on the Pi: a `lan` device unplugged 60–90 s; router restart; data size after a few days.
4. After the backuppool copy (k3s-1): `zpool clear backuppool`, scrub; check R12.
5. Later: log "disabled in config" for modules that are off and unavailable; Firebird cgroup check on a NAS with Firebird.

## Blocked / waiting

- Nothing.

## Done recently

- 2026-12-14: PRs #20 (M8 on TrueNAS, partuuid fix, R9 over R8) and #21 (ADR 008 versions) merged.
- 2026-12-14: M8 accepted on Truenas-Mohai (25.10.8, no Firebird): fbmon as Custom App `fbmon`; scrub + hang → R9 90 % top; partuuid vdev → disk fixed.
- 2026-12-14: PR #18 merged (M10 Pi acceptance notes); `wip/szazo/m10-pi-plan` deleted.
- 2026-12-14: M10 accepted on a Raspberry Pi 3: cable test → R14 "own network link" 90 %; 27 MB, 1.3 % CPU after 33 min.
- 2026-12-13: M10 merged (PRs #12–#17): Network page, outages + trigger, R14, net-path, network-watch examples, arm64 cross-build, network lab with 4 passing scenarios.
