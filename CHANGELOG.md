# Changelog

Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

- fbmon M1 core UI: runs (start/stop with profile switch, resumed after restart),
  manual profile switch, marks (`POST /api/marks`, `/mark` bookmark page, "hang"
  keyword event), Modules page with an enabled switch that is saved to `fbmon.yaml`
  (comments kept) and applied live, metric catalog and bucketed query API
  (`/api/metrics/query`), Timeline page with uPlot (shared cursor, marks as lines,
  gaps shown, drag to zoom), Events page with Tabulator (search, filters, sort,
  CSV, "show on timeline").
- `demo` module: sine and sawtooth test signal, off by default.
- Vendored uPlot 1.6.32 and Tabulator 6.7.1 (MIT) in `web/vendor/`.
- fbmon M0 skeleton: YAML config with defaults and env overrides, SQLite store
  (WAL, migrations, batched metric writes), module registry and manager,
  light/detailed scheduler with skip-if-running and per-cycle budget, event bus,
  HTTP server with `/api/health` and an embedded empty UI.
- `deploy/Dockerfile` (alpine runtime, `fbmon -healthcheck`), `deploy/fbmon.example.yaml`,
  compose examples in `deploy/examples/` and `deploy/docker-compose.dev.yml` (SPEC §11).
- `Makefile` with `build`, `test`, `lint`, `image`, `dev-up`, `compose-check`; runs Go in
  Docker when no local toolchain is installed.
- Team workflow (0c456f3) installed on 2026-12-07.
