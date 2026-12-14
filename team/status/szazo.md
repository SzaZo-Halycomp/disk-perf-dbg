# Status: szazo

- **Updated:** 2026-12-14 20:44 on k3s-1
- **Branch:** wip/szazo/m9-readme
- **Last session note:** team/sessions/2026-12/2026-12-14-szazo-m9-readme.md

## Now (claimed)

- **m9-readme**: M9 PR 4: README (TrueNAS SCALE deploy), soak and resource results, M9 accepted, release 1.0.0

## Next

1. After about 2026-12-15 19:00: read `soak.tsv` on the NAS (`/mnt/<pool>/fbmon/`), check that RSS and fds are flat.
2. Deploy `main` to the NAS and check the Settings page there.
3. Fill every `TODO(soak)` (README, SPEC §11.6, docs/CLAUDE.md M9 acceptance) with the soak numbers; `grep -rn 'TODO(soak)'` must be empty before finish.
4. `/workflow-finish`; after merge, release 1.0.0 (`./setup/release.sh 1.0.0`, tag and GitHub Release only when asked).
5. Debug-kit idea (user): plan with the user (path, tools, read-only rules).
6. Pi (off): deploy the newest tag; optional tests. HGST load cycles; backuppool clear and scrub; log "disabled in config"; Firebird cgroup check.

## Blocked / waiting

- Nothing.

## Done recently

- 2026-12-14: m9-settings: Settings page (live thresholds and retention, Docker test, Compact database) (PR to `main`).
- 2026-12-14: PR #23 merged (retention and rollups); PR #24 opened (runs + retention fix); soak started on the NAS.
- 2026-12-14: v0.1.0 released (tag, GitHub Release); Truenas-Mohai runs `fbmon:v0.1.0`; merged wip branches deleted.
- 2026-12-14: PRs #20 (M8 on TrueNAS, partuuid fix, R9 over R8) and #21 (ADR 008 versions) merged.
- 2026-12-14: M8 accepted on Truenas-Mohai (25.10.8, no Firebird): fbmon as Custom App `fbmon`; scrub + hang → R9 90 % top; partuuid vdev → disk fixed.
