# Status: szazo

- **Updated:** 2026-12-14 18:55 on k3s-1
- **Branch:** wip/szazo/m9-runs
- **Last session note:** team/sessions/2026-12/2026-12-14-szazo-m10-wrapup.md

## Now (claimed)

- M9 hardening, PR 2: runs (keep, rename, notes, compare); PR #23 (retention) merged
- M9 24 h soak on Truenas-Mohai (v0.1.0): sampler `/mnt/MohaiPool/fbmon/soak.sh` writes `soak.tsv` every 10 min until about 2026-12-15 19:00

## Next

1. M9 PR 3, Settings page: thresholds, retention, Docker test button, "Compact database" (VACUUM, pauses collection: ~2 min on the 1.2 GB test DB).
2. M9 PR 4: README with TrueNAS SCALE steps; soak and resource results; M9 accepted; release 1.0.0.
3. Idea (user, 2026-12-14): a debug kit in the image, e.g. `/srv/debug` with instructions for Claude, so Claude Code installed inside a running container can read logs, the database and `/host/proc` to debug fbmon. Plan with the user: path, read-only rules (SPEC §10), what tools it needs on Alpine.
4. Pi (off since 2026-12-14): deploy v0.1.0 (`git archive v0.1.0`, `make image VERSION=v0.1.0`, `~/netwatch` to `fbmon:v0.1.0`); optional tests (LAN device, router restart).
5. Watch the HGST in boot-pool (sdc, USB, 276,053 load cycles): `smart.load_cycles_per_h` on Truenas-Mohai (alert > 20/h).
6. After the backuppool copy (k3s-1): `zpool clear backuppool`, scrub; check R12.
7. Later: log "disabled in config" for modules that are off and unavailable; Firebird cgroup check on a NAS with Firebird.

## Blocked / waiting

- Nothing.

## Done recently

- 2026-12-14: v0.1.0 released (tag, GitHub Release); Truenas-Mohai runs `fbmon:v0.1.0`; merged wip branches deleted.
- 2026-12-14: PRs #20 (M8 on TrueNAS, partuuid fix, R9 over R8) and #21 (ADR 008 versions) merged.
- 2026-12-14: M8 accepted on Truenas-Mohai (25.10.8, no Firebird): fbmon as Custom App `fbmon`; scrub + hang → R9 90 % top; partuuid vdev → disk fixed.
- 2026-12-14: PR #18 merged (M10 Pi acceptance notes); `wip/szazo/m10-pi-plan` deleted.
- 2026-12-14: M10 accepted on a Raspberry Pi 3: cable test → R14 "own network link" 90 %; 27 MB, 1.3 % CPU after 33 min.
