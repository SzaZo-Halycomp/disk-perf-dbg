# m9-settings: 2026-12-14

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m9-settings
- **Status file:** team/status/szazo.md

## Goal

M9 PR 3: the Settings page (SPEC §9): thresholds, retention, Docker test button and a
"Compact database" button.

## Done

- PR #24 (runs + retention fix) merged; topic claimed.
- `core.Settings` + `LiveSettings` (validate, persist, onChange) on `Config.Live`;
  `SetSettingsInFile` writes them to fbmon.yaml and keeps comments.
- Applied live: detector `SetConfig`, runs `SetMarkKeyword`, retention `SetDays`; fb-probe,
  fb-mon, fsync-probe and the report engine read the live thresholds each time.
- `store.Info` / `store.Compact` (WAL checkpoint, auto_vacuum = INCREMENTAL, VACUUM).
- API: `GET/PUT /api/settings`, `POST /api/docker/test`, `POST /api/store/compact`
  (background, 202; 409 when running or disk free < DB size).
- `web/js/settings.js` rewritten: thresholds, retention, Firebird test, Docker test, database card.
- Tests: core, store, web. SPEC §4.4 and §9, changelog fragment.
- Live on fbmon-test: save and revert of fsync_ms, 400 on bad values, Docker test found fb-dev,
  compact of 1.2 GB took 40 s (second request 409).

## Decisions

- Settings apply live; retention at the next nightly cleanup. Compact is asynchronous because
  VACUUM can outlast the 60 s HTTP write timeout. No ADR needed (SPEC §9 already lists the page).

## Open questions

- During a compact the collectors log `context deadline exceeded` and one health check
  failed shortly after. Accepted and documented; the UI warns before it starts.

## Next steps

1. Reviewer: look at the live-settings wiring in `cmd/fbmon/main.go` and the locking in
   `core/settings.go`, `core/incidents.go` and `core/retention.go`; and at the page in a
   browser on port 18080 (it was checked through the API only).
2. After the merge: run `./setup/cleanup.sh`.

## Files touched

`cmd/fbmon/main.go`, `internal/core/{config,configfile,incidents,retention,runs,settings}.go`,
`internal/store/{store,compact}.go`, `internal/web/{api,server,settings}.go`,
`internal/modules/{fbmon,fbprobe,fsyncprobe}`, `internal/report/engine.go`,
`web/js/settings.js`, `web/css/app.css`, `docs/SPEC.md`, tests, `changes/unreleased/szazo-m9-settings.md`.
