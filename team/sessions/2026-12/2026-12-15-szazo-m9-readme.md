# m9-readme: 2026-12-15

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m9-readme
- **Status file:** team/status/szazo/k3s-1.md

## Goal

Pick up m9-readme while the 24 h soak runs on the NAS. Meanwhile, upgrade team-workflow.

## Done

- team-workflow upgraded v0.2.0 -> v0.5.1 with `/workflow-update`. PR #27 squash-merged into
  `main` (13:08 UTC). CI gitleaks and lint both passed.
- Before the upgrade, deleted the old merged `wip/szazo/team-workflow-update` (PR #25), both
  local and on origin. The installer refuses to start while that branch exists.
- Merged `origin/main` into this branch (merge commit 391671f, no conflicts).
- Status file moved to the per-machine layout: `team/status/szazo.md` ->
  `team/status/szazo/k3s-1.md` (ADR 031, `./setup/status-file.sh --create`).
- disk-perf-dbg is now under the fleet coordinator session. It gets status reports and PR
  links; it does not merge.
- The soak was not read yet: it ends about 2026-12-15 19:00.

## Decisions

- None. No ADR.

## Open questions

- README install steps name `v1.0.0`; that tag does not exist until the release.

## Next steps

1. After about 2026-12-15 19:00: `ssh root@<nas> cat /mnt/<pool>/fbmon/soak.tsv` (NAS address
   and pool are in your own notes, not the repo). Columns: RSS, HWM, CPU ticks (100/s),
   threads, fds, data kB. At 2026-12-14 17:03: 23 MB RSS, 12 threads, 12 fds. Check that RSS
   and fds stay flat.
2. Fill every `TODO(soak)` in `README.md`, `docs/SPEC.md` §11.6 and `docs/CLAUDE.md` (M9)
   with those numbers and the acceptance date. `grep -rn 'TODO(soak)' README.md docs/` must find
   nothing.
3. Deploy `main` to the NAS (README "Upgrade" steps) and confirm the Settings page there.
4. `/workflow-finish` -> PR; send the PR link to the fleet coordinator session. Do not merge.
   After the user merges: `./setup/release.sh 1.0.0`, then tag `v1.0.0` and
   `gh release create` (ADR 008), only when the user asks.
5. Later: debug-kit idea (plan with the user); Pi deploy and optional tests.

## Files touched

- team/sessions/2026-12/2026-12-15-szazo-m9-readme.md
- team/status/szazo/k3s-1.md (moved from team/status/szazo.md)
- (via the merge of `main`: the 21 team-workflow files of PR #27)
