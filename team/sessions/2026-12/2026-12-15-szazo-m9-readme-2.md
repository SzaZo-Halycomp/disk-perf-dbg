# m9-readme: 2026-12-15

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m9-readme
- **Status file:** team/status/szazo/k3s-1.md

## Goal

Read the 24 h soak, deploy `main` to the NAS, fill the soak results, accept M9 and finish the topic.

## Done

- Soak: 24 h, 2026-12-14 17:03 to 2026-12-15 17:03, `fbmon:v0.1.0`, 145 samples. RSS
  22.5 -> 23.8 MB (peak 24.3 MB; MB = kB/1024), fds 12, threads 12, CPU 0.02 %. No growth.
  `soak.sh` stopped at 17:12.
- Deployed `main` (`fbmon:v0.1.0-11-g459f51c`) to the NAS. The app pins a version tag, so
  `app.redeploy` alone does nothing: the image line in `/mnt/<pool>/fbmon/fbmon-app.yml` was
  changed and applied with `midclt call -j app.update`. Previous YAML kept as
  `fbmon-app.yml.v0.1.0`; `fbmon:v0.1.0` and the old `:latest` images kept for rollback.
- Checked on the NAS: health ok, 7 modules run, Settings API loads, Docker test ok (16
  containers), DB 59 MB with no free pages (Compact not needed). Page is `/#settings`.
- Filled every `TODO(soak)` (README, SPEC §11.6, docs/CLAUDE.md M9 accepted 2026-12-15).
- README "Upgrade" and SPEC §11.6 now describe the version-tag upgrade with `app.update`.
- Finish requested by the fleet coordinator session (user wants fbmon tomorrow).

## Decisions

- None. No ADR.

## Open questions

- README install steps name `v1.0.0`; the tag comes with the release after the merge.

## Next steps

1. Reviewer: check README "Upgrade" (the `app.update` command and quoting) and the soak numbers.
2. After the merge (squash): `./setup/release.sh 1.0.0`, tag `v1.0.0` and GitHub Release only
   when the user asks; then run `./setup/cleanup.sh`.
3. Later: debug-kit idea (plan with the user); Pi deploy and optional tests.

## Files touched

- README.md, docs/SPEC.md, docs/CLAUDE.md
- team/sessions/2026-12/2026-12-15-szazo-m9-readme-2.md, team/status/szazo/k3s-1.md
