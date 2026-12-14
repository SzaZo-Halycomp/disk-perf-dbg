# Status: szazo

- **Updated:** 2026-12-14 19:37 on k3s-1
- **Branch:** wip/szazo/m9-runs
- **Last session note:** team/sessions/2026-12/2026-12-14-szazo-m9-runs.md

## Now (claimed)

- M9 hardening: PR #24 (runs edit/keep/compare + retention fix) open; then PR 3 Settings
- M9 24 h soak on Truenas-Mohai (v0.1.0): `/mnt/MohaiPool/fbmon/soak.tsv` every 10 min until about 2026-12-15 19:00

## Next

1. Merge PR #24 (`gh pr merge 24 --merge`), then branch `wip/szazo/m9-settings` from main.
2. M9 PR 3, Settings page (`web/js/settings.js`): thresholds, retention, Docker test button, "Compact database" (VACUUM, with a warning that it pauses collection).
3. After about 2026-12-15 19:00: read `/mnt/MohaiPool/fbmon/soak.tsv` (`ssh root@192.168.1.10`), check that RSS is flat, then deploy main to the NAS.
4. M9 PR 4: README (TrueNAS SCALE), soak and resource results, M9 accepted, release 1.0.0 (`./setup/release.sh`).
5. Debug-kit idea (user): a folder in the image with Claude instructions; plan it with the user (path, tools, read-only rules).
6. Pi (off): deploy the newest tag; optional tests. HGST load cycles; backuppool clear and scrub; log "disabled in config"; Firebird cgroup check.

## Blocked / waiting

- Nothing.

## Done recently

- 2026-12-14: PR #23 merged (retention and rollups); PR #24 opened (runs + retention fix); soak started on the NAS.
- 2026-12-14: v0.1.0 released (tag, GitHub Release); Truenas-Mohai runs `fbmon:v0.1.0`; merged wip branches deleted.
- 2026-12-14: PRs #20 (M8 on TrueNAS, partuuid fix, R9 over R8) and #21 (ADR 008 versions) merged.
- 2026-12-14: M8 accepted on Truenas-Mohai (25.10.8, no Firebird): fbmon as Custom App `fbmon`; scrub + hang → R9 90 % top; partuuid vdev → disk fixed.
- 2026-12-14: PR #18 merged (M10 Pi acceptance notes); `wip/szazo/m10-pi-plan` deleted.
