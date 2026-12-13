# Status: szazo

- **Updated:** 2026-12-13 21:35 on k3s-1
- **Branch:** wip/szazo/m10-pi-plan
- **Last session note:** team/sessions/2026-12/2026-12-13-szazo-m10-pi-plan.md

## Now (claimed)

- m10-pi-plan: M10 acceptance on a Raspberry Pi (network watch, cable test), planned for 2026-12-14

## Next

1. szazo: flash Raspberry Pi OS Lite (64-bit) with Imager: hostname `netwatch`, user `pi`, SSH public-key only (paste k3s-1's `~/.ssh/id_ed25519.pub`), no Wi-Fi; boot wired, note its IP from the router.
2. Claude via `ssh pi@<ip>`: check aarch64; `sudo apt install -y docker.io docker-buildx docker-compose make`; `usermod -aG docker pi`.
3. `git archive main | ssh pi@<ip> 'mkdir -p fbmon && tar -x -C fbmon'`; on the Pi `make image`.
4. `~/netwatch` from `deploy/examples/network-watch.yml` + `network-watch.fbmon.yaml` (`raw_retention_days: 3`); `docker compose up -d`.
5. Check discovery (router, ISP gateway, 1.1.1.1, 8.8.8.8); add k3s-1 (192.168.201.81) as `lan`; host, ping, net-path running.
6. Cable test: unplug the Pi 60–90 s → incident, link down/up events, R14 "This machine's own network link" (90 %).
7. Optional: switch behind a `lan` target; router restart. Then resources after 30+ min (< 50 MB, < 2 % CPU), data size; record M10 acceptance in SPEC/CHANGELOG.
8. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
9. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`).

## Blocked / waiting

- The Pi's IP address (from the router; k3s-1 cannot resolve `.local`, no scanning).
- M8 acceptance needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-13: M10 merged (PRs #12–#17): Network page, outages + trigger, R14, net-path, network-watch examples, arm64 cross-build, network lab with 4 passing scenarios.
- 2026-12-13: Test fbmon: all 18 modules on again; network lab stopped.
- 2026-12-13: All old `wip/szazo/*` branches deleted (15 merged); `wip/szazo/bootstrap` (superseded drafts) deleted too.
- 2026-12-13: k3s-1 SSH key `~/.ssh/id_ed25519` for the Pi.
- 2026-12-13: PR #11 merged: timeline drew nothing with > 50 charts ticked.
