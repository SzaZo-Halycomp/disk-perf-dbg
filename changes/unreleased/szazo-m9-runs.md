### Added

- Runs page (M9): rename a run, edit its notes, keep it (its raw data is never deleted),
  and compare two runs: avg, p50, p95 and max of every metric side by side, biggest
  changes first. API: `PATCH /api/runs/{id}`, `GET /api/runs/compare?a&b`.

### Fixed

- Retention: the first cleanup on a large database no longer blocks writes for minutes
  (oldest point found through the index; no automatic `VACUUM` of an older database).
