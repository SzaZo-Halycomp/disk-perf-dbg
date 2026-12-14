# Status: szazo

- **Updated:** 2026-12-14 11:05 on k3s-1
- **Branch:** wip/szazo/m10-wrapup
- **Last session note:** team/sessions/2026-12/2026-12-14-szazo-m10-wrapup.md

## Now (claimed)

- m10-wrapup: M10 done and merged; Pi network watch keeps running (192.168.201.158)

## Next

1. Optional on the Pi: a `lan` device unplugged 60–90 s → R14 names it; router restart → "restart or power loss likely"; `du -sh ~/netwatch/data` after a few days.
2. After the backuppool copy: `zpool clear backuppool`, scrub; see whether R12 reports new checksum errors (USB hub suspected).
3. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`).
4. Pi update to a newer main: steps in `2026-12-14-szazo-m10-wrapup.md`.

## Blocked / waiting

- M8 acceptance needs to know whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.

## Done recently

- 2026-12-14: PR #18 merged (M10 Pi acceptance notes); `wip/szazo/m10-pi-plan` deleted.
- 2026-12-14: M10 accepted on a Raspberry Pi 3: cable test → R14 "own network link" 90 %; 27 MB, 1.3 % CPU after 33 min.
- 2026-12-13: M10 merged (PRs #12–#17): Network page, outages + trigger, R14, net-path, network-watch examples, arm64 cross-build, network lab with 4 passing scenarios.
- 2026-12-13: Test fbmon: all 18 modules on again; network lab stopped.
- 2026-12-13: All old `wip/szazo/*` branches deleted (15 merged); `wip/szazo/bootstrap` (superseded drafts) deleted too.
