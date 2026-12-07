# Changelog

Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

- fbmon M0 skeleton: YAML config with defaults and env overrides, SQLite store
  (WAL, migrations, batched metric writes), module registry and manager,
  light/detailed scheduler with skip-if-running and per-cycle budget, event bus,
  HTTP server with `/api/health` and an embedded empty UI.
- `deploy/Dockerfile` (alpine runtime, `fbmon -healthcheck`), `deploy/fbmon.example.yaml`,
  compose examples in `deploy/examples/` and `deploy/docker-compose.dev.yml` (SPEC §11).
- `Makefile` with `build`, `test`, `lint`, `image`, `dev-up`, `compose-check`; runs Go in
  Docker when no local toolchain is installed.
- Team workflow (0c456f3) installed on 2026-12-07.
