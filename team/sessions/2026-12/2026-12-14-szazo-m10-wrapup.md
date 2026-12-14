# m10-wrapup: 2026-12-14

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m10-wrapup
- **Status file:** team/status/szazo.md

## Goal

Close M10 after the Raspberry Pi acceptance (details: `2026-12-14-szazo-m10-pi-plan.md`).

## Done

- PR #18 merged (main af75892): Pi plan, M10 acceptance in `docs/SPEC.md` §11.6 and open items, `docs/CLAUDE.md` M10, `CHANGELOG.md`.
- `wip/szazo/m10-pi-plan` deleted, local and remote; no other `wip/szazo/*` branch left.
- The Pi keeps running the network watch: Raspberry Pi 3 Model B, 192.168.201.158, UI `http://192.168.201.158:8080`, `~/netwatch` (compose, config, data), source in `~/fbmon`. SSH from k3s-1: `ssh pi@192.168.201.158` (key `~/.ssh/id_ed25519`). `pi` is in group docker, so no sudo is needed for fbmon; sudo asks for szazo's password.
- Test fbmon on k3s-1 (`make test-up`, port 18080) still runs all 18 modules.

## Decisions

- M10 accepted; the optional Pi tests (LAN device, router restart) are left for later.

## Next steps

1. Optional on the Pi: add an always-on device behind the router as a `lan` target (Network page or `PUT /api/network` with the full list), unplug it 60–90 s → R14 "<device> in the local network"; router restart → "restart or power loss likely" (cuts the internet for everyone). Check `du -sh ~/netwatch/data` after a few days (expected a few hundred MB at most).
2. After the backuppool copy on k3s-1 finishes: `zpool clear backuppool`, then a scrub; see whether R12 reports new checksum errors (USB hub suspected).
3. M8 acceptance on TrueNAS (SPEC §11.1, steps in `2026-12-12-szazo-m8-platform.md`); first ask szazo whether Firebird runs as an app on the TrueNAS (192.168.1.10) and on which pool.
4. To update the Pi to a newer main: `git archive origin/main | ssh pi@192.168.201.158 'rm -rf fbmon && mkdir fbmon && tar -x -C fbmon'`, then on the Pi `cd fbmon && make image && cd ~/netwatch && docker compose up -d`.

## Files touched

- `team/status/szazo.md`, this note
