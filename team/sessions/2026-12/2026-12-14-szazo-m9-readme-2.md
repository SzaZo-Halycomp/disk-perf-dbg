# m9-readme: 2026-12-14

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m9-readme
- **Status file:** team/status/szazo.md

## Goal

M9 PR 4: get the docs ready for the soak results while the 24 h soak runs on the NAS.

## Done

- Deploy to the NAS put on hold on purpose: `app.redeploy` would restart fbmon and spoil the
  running soak. Deploy after the soak is read.
- `AGENTS.md`: map row for `README.md`; the `docs/CLAUDE.md` row now says milestones M0–M10.
- `docs/CLAUDE.md` M9: draft "Accepted ..." line (style of M8/M10), PRs #23, #24, #26 named.
- `README.md` "Data and resources" and `docs/SPEC.md` §11.6 (after the 21 MB / 0.02 % line):
  one soak sentence each.
- Every missing number or date is the visible marker `TODO(soak)` (7 markers in 3 files).
- Checks: markdownlint-cli2 v0.17.2 (Docker) 0 errors; `.github/scripts/check-index.sh` ok;
  gitleaks clean.

## Decisions

- No ADR. Placeholders are plain text, not HTML comments, so they cannot ship unnoticed.

## Open questions

- README install steps name `v1.0.0`; that tag does not exist until the release.

## Next steps

1. After about 2026-12-15 19:00: `ssh root@<nas> cat /mnt/<pool>/fbmon/soak.tsv` (NAS address
   and pool are in your own notes, not the repo). Columns: RSS, HWM, CPU ticks (100/s),
   threads, fds, data kB. At 2026-12-14 17:03: 23 MB RSS, 12 threads, 12 fds. Check that RSS
   and fds stay flat.
2. Fill every `TODO(soak)` in `README.md`, `docs/SPEC.md` §11.6 and `docs/CLAUDE.md` (M9)
   with those numbers and the acceptance date. `grep -rn 'TODO(soak)' .` must find nothing.
3. Deploy `main` to the NAS (README "Upgrade" steps) and confirm the Settings page there.
4. `/workflow-finish` → PR; after the user merges: `./setup/release.sh 1.0.0`, then tag
   `v1.0.0` and `gh release create` (ADR 008), only when the user asks.
5. Later: debug-kit idea (plan with the user); Pi deploy and optional tests.

## Files touched

- AGENTS.md
- README.md
- docs/CLAUDE.md
- docs/SPEC.md
- team/status/szazo.md
