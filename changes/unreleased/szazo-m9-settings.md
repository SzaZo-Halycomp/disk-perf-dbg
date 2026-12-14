### Added

- Settings page (M9): edit the incident thresholds (0 switches a trigger off), the burst
  window, the mark keyword and the retention days. They are saved to `fbmon.yaml` (comments
  kept) and applied without a restart. API: `GET/PUT /api/settings`.
- Docker test button on the Settings page: checks the socket, counts running containers and
  looks up `firebird.container`. API: `POST /api/docker/test`.
- Database card on the Settings page: size, free pages, WAL, disk free and auto_vacuum mode,
  with a **Compact database** button (VACUUM). It pauses collection and the UI until it ends,
  and switches a database made before M9 to incremental auto_vacuum.
  API: `POST /api/store/compact`.
