# m10-pi-plan: 2026-12-14

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m10-pi-plan
- **Status file:** team/status/szazo.md

## Goal

M10 acceptance on a Raspberry Pi: network watch, cable test, resources (plan: `2026-12-13-szazo-m10-pi-plan.md`).

## Done

- Pi: Raspberry Pi 3 Model B, Raspberry Pi OS Lite 64-bit (Debian 13), hostname `netwatch`, IP 192.168.201.158 (wired). SSH `pi@` with k3s-1's `~/.ssh/id_ed25519` (first flash had another key; re-flashed).
- Imager had set up Wi-Fi ("Balaton-IoT", second default route): turned off (`nmcli radio wifi off`, autoconnect no).
- Installed `docker.io docker-buildx docker-compose make` (sudo worked through `timestamp_type=global`, szazo's own sudo login; `sudo -k` after). `pi` in group docker.
- `git archive origin/main` (cdb2c33) → `~/fbmon`; `make image` on the Pi: 9 min, `fbmon:latest` 42 MB.
- `~/netwatch` from the network-watch examples, `raw_retention_days: 3`; running (`restart: unless-stopped`), UI `http://192.168.201.158:8080`. Discovery: router 192.168.201.1, ISP 145.236.238.214 (skips private 10.1.201.1), 1.1.1.1, 8.8.8.8; k3s-1 192.168.201.81 added as `lan`.
- Cable test: link down 10:19:01–10:22:21 (3m20s; szazo thought ~80 s). Incident 1 (`net_outage`), Events link/address/gateway down and up, R14 90 % "This machine's own network link was down…", no other rule fired.
- Resources after 33 min: 27 MB RSS, 1.3 % CPU (60 s), 5.6 MB data (~55 MB/day raw). `docker stats` shows 0 B memory: Pi OS has `cgroup_disable=memory`.
- Recorded in SPEC §11.6 and open items, `docs/CLAUDE.md` M10, CHANGELOG.

## Decisions

- M10 accepted. Optional Pi tests (LAN device, router restart) skipped by szazo; can run later.

## Next steps

1. Open a PR for this branch (plan + acceptance notes) when szazo asks.
2. Optional later on the Pi: unplug a switch behind a `lan` target; router restart. Check data size after a few days (`du -sh ~/netwatch/data`).
3. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors.
4. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`).

## Files touched

- `docs/SPEC.md`, `docs/CLAUDE.md`, `CHANGELOG.md`, `team/status/szazo.md`, this note
