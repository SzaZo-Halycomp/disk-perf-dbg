# m9-runs: 2026-12-14

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m9-runs
- **Status file:** team/status/szazo.md

## Goal

Release v0.1.0 and deploy it, start the M9 soak, then M9 PR 1 (retention) and PR 2 (runs).

## Done

- v0.1.0: tag on 236b869, GitHub Release. Merged wip branches deleted.
- Truenas-Mohai runs `fbmon:v0.1.0`. The image was loaded with `docker save | ssh docker load`. The app was pinned with `midclt call -j app.update fbmon` and `/mnt/MohaiPool/fbmon/fbmon-app.yml`. The old `fbmon:latest` is kept for going back.
- The Pi was not deployed: it is switched off.
- 24 h soak started on the NAS. `/mnt/MohaiPool/fbmon/soak.sh` (nohup, runs for 26 h) writes `soak.tsv` every 10 min. Columns: RSS, HWM, CPU ticks (100/s), threads, fds, data kB. At 17:03: 23 MB, 12 threads, 12 fds.
- M9 audit: retention, rollups, run edit/compare and the Settings page were missing, and there is no README.
- PR #23 (merged), retention:
  - `internal/store/retention.go`, `internal/core/retention.go`;
  - hourly rollup into `point_1m`, nightly 03:00 cleanup, `store_state` table;
  - retention class per table (`store.EventTable.Retention`, `ModuleInfo.OtherTables`);
  - the timeline reads rollups before `RawCutoff`.
- PR #24 (open, CI green), runs:
  - `PATCH /api/runs/{id}`, `GET /api/runs/compare` (`Store.RangeStats`), `web/js/runs.js` (edit, keep, compare table).
  - It also fixes #23: on the 1.2 GB `deploy/dev/test` DB the first cleanup blocked writes for 4.5 min. MIN(ts) is now read per metric, and there is no automatic VACUUM.
- Lesson added to `docs/lessons.md` (store/SQLite). Changelog fragment `changes/unreleased/szazo-m9-runs.md`.

## Decisions

- No automatic VACUUM. Pre-M9 DBs reuse free pages; a "Compact database" button is planned for Settings.
- How long tables are kept:
  - `disk_info`: forever;
  - outages, path changes, config changes, SMART, TrueNAS jobs, fb_log: as long as the rollups;
  - raw data ±2 min around incidents: as long as the rollups.

## Open questions

- The user's debug-kit idea (a folder in the image with Claude instructions): path, which tools to install, and read-only or not. Ask when planning it.

## Next steps

1. Merge PR #24 (`gh pr merge 24 --merge`), then branch `wip/szazo/m9-settings` from main.
2. M9 PR 3, Settings page (`web/js/settings.js`): thresholds, retention, Docker test button, "Compact database" (VACUUM, with a warning that it pauses collection).
3. After about 2026-12-15 19:00: read `/mnt/MohaiPool/fbmon/soak.tsv` (`ssh root@192.168.1.10`). Check that RSS stays flat. Then deploy main to the NAS (same steps as v0.1.0).
4. M9 PR 4: README with the TrueNAS SCALE steps, soak and resource results, M9 accepted, release 1.0.0 (`./setup/release.sh`).
5. Debug-kit idea: plan it with the user.
6. Pi: when it is on, deploy (`git archive <tag>`, `make image VERSION=<tag>` on the Pi, point `~/netwatch` to the new image).

## Files touched

internal/store/{retention,runs,query,store,migrations,events}.go, internal/core/{retention,runs,module,manager}.go, internal/web/api.go, web/js/runs.js, cmd/fbmon/main.go, internal/modules/*, docs/SPEC.md, docs/lessons.md, docs/INDEX.md, CHANGELOG.md, changes/unreleased/szazo-m9-runs.md
