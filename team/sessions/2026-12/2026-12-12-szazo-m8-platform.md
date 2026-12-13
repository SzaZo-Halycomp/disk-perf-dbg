# m8-platform: 2026-12-12

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Status file:** team/status/szazo.md

## Goal

Plan the M8 acceptance deployment on TrueNAS (SPEC §11.1). No code changes.

## Done

- PR #10 is still open; CI green. Nothing new to push except this note.
- Deployment steps worked out from SPEC §11.0/§11.1/§11.6, `deploy/examples/truenas-full.yml`
  and `.fbmon.yaml`. fbmon overlays `/config/fbmon.yaml` on built-in defaults
  (`internal/core/defaults.yaml`), so the config only needs the differences. The steps
  are in "Next steps" below.

## Decisions

- No ADR. Run without `privileged` first: SMART via SYS_RAWIO + `:r` devices is one of
  the things to verify (SPEC §13).

## Open questions

- Does the TrueNAS at 192.168.1.10 run Firebird as an app, and on which pool? Without
  Firebird on a pool, the R9 check proves nothing (step 3 needs it).
- Is port 8080 free on the NAS? If not, set `server.listen` in the config.

## Next steps

1. Merge PR #10 (szazo).
2. Build and copy: `make image`, `docker save fbmon:latest | gzip > fbmon.tar.gz`, scp it
   to `/mnt/<pool>/fbmon/` (also create `config/` and `data/` there); on the NAS
   `docker load < fbmon.tar.gz`.
3. On the NAS, collect: the Firebird container name and its mounts (`docker inspect`),
   disks (`ls /sys/block`), pools, `head -3 /proc/spl/kstat/zfs/<pool>/txgs`, port 8080.
4. `/mnt/<pool>/fbmon/config/fbmon.yaml`: `firebird` (container, 127.0.0.1:3050,
   database path inside the container); `fsync-probe dir: /probe`; `fb-probe db_path`
   next to the DB; `fb-trace db_pattern`; `truenas-jobs enabled: true` (localhost, no TLS
   issue).
5. Apps → Custom App → Install via YAML with `truenas-full.yml`: `devices` = exactly the
   disks found (a missing one stops the app), real `FB_PASSWORD`, a new
   `TRUENAS_API_KEY` (not the k3s-1 test key), `/probe` = the DB's dataset, no
   `privileged`.
6. Check on `http://192.168.1.10:8080/`: all modules available; `zfs.txg_sync_max_ms`
   per pool; Events → SMART one row per disk; cgroup pressure of the Firebird
   container; Events → TrueNAS jobs.
7. R9: load Firebird, start a scrub on the DB's pool, mark "hang", range report.
   Expected R9 top at 75 %.
8. Write the SPEC §13 answers (txgs format, smartctl without privileged, API methods)
   and tick the last PR #10 test-plan box.
9. Later: M7 await weighting; M6 follow-ups (`incident_id` in event rows, lock pending
   from fb-mon, shorter incident chart list); delete wip/szazo/bootstrap (ask first);
   M9 (docs/CLAUDE.md).

## Files touched

`team/sessions/2026-12/2026-12-12-szazo-m8-platform.md`, `team/status/szazo.md`
