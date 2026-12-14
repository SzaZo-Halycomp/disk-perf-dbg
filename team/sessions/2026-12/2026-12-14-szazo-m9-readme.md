# m9-readme: 2026-12-14

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m9-readme
- **Status file:** team/status/szazo.md

## Goal

M9 PR 4: README (TrueNAS SCALE deploy), soak and resource results, M9 accepted, release 1.0.0.

## Done

- PR #26 (Settings page) squash-merged to `main` (e44d8da).
- Claimed `m9-readme` (`./setup/claim.sh`).
- New `README.md` (none existed): what fbmon is (no login: trusted LAN only), what you get,
  TrueNAS SCALE install in 8 steps (build image, `docker save | ssh docker load`, dataset
  `<pool>/fbmon` with config/data/probe, probe on the Firebird dataset, config from
  `deploy/examples/truenas-full.fbmon.yaml`, secrets in a root-only `env_file`, Custom App via
  YAML or `midclt call -j app.create`, Modules and Settings tests, mark bookmark), the
  `deploy/examples` table, Pi note, upgrade and rollback (`midclt call -j app.redeploy fbmon`),
  "Using it during a hang", "Data and resources" (retention, Compact, 21 MB / 0.02 % CPU), development.
- `changes/unreleased/szazo-m9-readme.md` ("Added: README").
- Checks: markdownlint-cli2 v0.17.2 (Docker) 0 errors; `./setup/release.sh --check` ok; gitleaks clean.

## Decisions

- No ADR. Docs use placeholders (`<nas>`, `<pool>`, `<app>`) because the repo is public.
- The API key step points to the TrueNAS UI (API Keys); `midclt api_key.create` parameters were not verified on 25.10.

## Open questions

- README install steps name `v1.0.0`; that tag does not exist until the release.

## Next steps

1. After about 2026-12-15 19:00: `ssh root@<nas> cat /mnt/<pool>/fbmon/soak.tsv` (the NAS
   address and pool are in your own notes, not the repo). Columns: RSS, HWM, CPU ticks (100/s),
   threads, fds, data kB. At 2026-12-14 17:03: 23 MB RSS, 12 threads, 12 fds. Check RSS and fds stay flat.
2. Deploy `main` to the NAS (README "Upgrade" steps) and confirm the Settings page there.
3. Add the soak results to README "Data and resources", `docs/SPEC.md` and `docs/CLAUDE.md`;
   mark M9 accepted in `docs/CLAUDE.md`. Optionally add README.md to the AGENTS.md map.
4. `/workflow-finish` → PR; after the user merges: `./setup/release.sh 1.0.0`, then tag `v1.0.0`
   and `gh release create` (ADR 008), only when the user asks.
5. Later: debug-kit idea (plan with the user); Pi deploy and optional tests.

## Files touched

- README.md (new)
- changes/unreleased/szazo-m9-readme.md (new)
- team/status/szazo.md
