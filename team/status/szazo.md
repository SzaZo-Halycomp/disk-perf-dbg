# Status: szazo

- **Updated:** 2026-12-14 11:00 on k3s-1
- **Branch:** wip/szazo/m10-pi-plan
- **Last session note:** team/sessions/2026-12/2026-12-14-szazo-m10-pi-plan.md

## Now (claimed)

- m10-pi-plan: M10 accepted on a Raspberry Pi 3; notes to merge

## Next

1. Open a PR for `wip/szazo/m10-pi-plan` (Pi plan + acceptance notes) when asked.
2. Optional on the Pi (192.168.201.158, `ssh pi@` from k3s-1): unplug a switch behind a `lan` target; router restart; data size after a few days.
3. After the copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
4. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`).

## Blocked / waiting

- M8 acceptance needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-14: M10 accepted on a Raspberry Pi 3: cable test → R14 "own network link" 90 %; 27 MB, 1.3 % CPU after 33 min.
- 2026-12-13: M10 merged (PRs #12–#17): Network page, outages + trigger, R14, net-path, network-watch examples, arm64 cross-build, network lab with 4 passing scenarios.
- 2026-12-13: Test fbmon: all 18 modules on again; network lab stopped.
- 2026-12-13: All old `wip/szazo/*` branches deleted (15 merged); `wip/szazo/bootstrap` (superseded drafts) deleted too.
- 2026-12-13: k3s-1 SSH key `~/.ssh/id_ed25519` for the Pi.
