# Status: szazo

- **Updated:** 2026-12-14 14:30 on k3s-1
- **Branch:** wip/szazo/m8-truenas
- **Last session note:** team/sessions/2026-12/2026-12-14-szazo-m10-wrapup.md

## Now (claimed)

- m8-truenas: M8 acceptance on the TrueNAS Truenas-Mohai (192.168.1.10, MohaiPool) without Firebird (no Firebird app there); Firebird parts stay open for a production NAS

## Next

1. Push `wip/szazo/m8-truenas` and open a PR (partuuid fix, R8/R9 ranking, M8 acceptance notes) when asked.
2. Watch the HGST in boot-pool (sdc, USB, 276,053 load cycles): fbmon's `smart.load_cycles_per_h` on Truenas-Mohai (alert > 20/h); replace the boot disks with a SATA SSD if it climbs.
3. Optional on the Pi: a `lan` device unplugged 60–90 s; router restart; data size after a few days.
4. After the backuppool copy (k3s-1): `zpool clear backuppool`, scrub; check R12.
5. Later: log "disabled in config" for modules that are off and unavailable; Firebird cgroup check on a NAS with Firebird.

## Blocked / waiting

- Nothing.

## Done recently

- 2026-12-14: M8 accepted on Truenas-Mohai (25.10.8, no Firebird): fbmon as Custom App `fbmon`; scrub + hang → R9 90 % top; partuuid vdev → disk fixed.
- 2026-12-14: PR #18 merged (M10 Pi acceptance notes); `wip/szazo/m10-pi-plan` deleted.
- 2026-12-14: M10 accepted on a Raspberry Pi 3: cable test → R14 "own network link" 90 %; 27 MB, 1.3 % CPU after 33 min.
- 2026-12-13: M10 merged (PRs #12–#17): Network page, outages + trigger, R14, net-path, network-watch examples, arm64 cross-build, network lab with 4 passing scenarios.
- 2026-12-13: Test fbmon: all 18 modules on again; network lab stopped.
