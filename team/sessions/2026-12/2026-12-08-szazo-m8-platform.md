# m8-platform: 2026-12-08

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Status file:** team/status/szazo.md

## Goal

M7 finished and merged (PR #9). M8 built: platform modules cgroup, zfs, smart and
truenas-jobs, rules R8/R9, R6 for containers, R11 for SMR and load cycles. PR #10 is open.

## Done

- Modules in `internal/modules/{cgroup,zfs,smart,truenasjobs}`, registered in
  `internal/modules/modules.go`. Fixtures are in `testdata/{cgroup,zfs,smart}`; the
  SMART JSON has serial numbers and WWNs removed.
- zfs: txg end times are converted with `CLOCK_MONOTONIC_RAW`, the clock of kstat
  `birth` (`/proc/uptime` is seconds off). A pool that is destroyed and created again
  (txg numbers go back) is handled.
- smart: `smartctl -j -i -A -g apm -n standby`. On k3s-1, sda and sdb were read;
  sdc–sdg stayed in standby.
- truenas-jobs: JSON-RPC at `/api/current`, falling back to `/websocket`. URL from
  `url` or `$TRUENAS_URL`, key from `$TRUENAS_API_KEY`. Tested against a fake server only.
- Rules in `internal/report/rules.go`:
  - R8 uses txgs whose sync overlapped the window.
  - R9 needs heavy jobs plus a symptom.
  - R4 now skips periodic pollers (fbmon's own 10 s connection made it fire).
- Report: NAS section (`model.go` `Platform`, `render.go`, `report.html.tmpl`) and CSVs.
- `deploy/scenarios/zfsstall.sh` (`make scenario S=zfsstall`): loop device behind a
  400 ms dm-delay, a ZFS pool on top, a mark, then a 32 MiB fsync write. R8 came out at
  85 % (63 s txg). Recorded as `testdata/report/r8_zfs_stall.json.gz`.
- `make test-up`:
  - Adds SYS_RAWIO and read-only `/dev/sd*` devices (`TEST_DISKS`).
  - Passes `--env-file deploy/dev/truenas.env` if that file exists (gitignored).
- UI: `fbmon.fmtNum` in `web/js/app.js` for event-table numbers. The timeline's
  default charts include `zfs.txg_sync_max_ms`.
- SPEC §5.1/§5.2 "As built", §6.3, §7.6, §8, §11.1 (devices `:r`), §12, §13; CHANGELOG.
- The throwaway pool `fbmontest`, its dm device and its image file were removed.

## Decisions

- No ADR. Tests run SMART read-only only (user approved: SYS_RAWIO plus `:r` devices,
  no self-tests).

## Open questions

- Not yet verified on TrueNAS: the txgs kstat format and smartctl without `privileged`
  (SPEC §13).

## Next steps

1. Review and merge PR #10. If CI fails, fix it on this branch.
2. TrueNAS live test:
   - Create `deploy/dev/truenas.env` with `TRUENAS_URL=https://<host>` and
     `TRUENAS_API_KEY=<key>`. Never commit it.
   - Run `make test-up`. Check the Modules page: truenas-jobs should be available.
     Check the Events → TrueNAS jobs tab.
3. R9 scenario: start a scrub on TrueNAS, set a mark ("hang") in fbmon, then generate
   a range report. The expected top verdict is R9.
4. M8 acceptance on TrueNAS (SPEC §11.1, `deploy/examples/truenas-full.yml`):
   - Pool txg times are visible.
   - SMART is listed for all disks.
   - The Firebird container's cgroup pressure is charted.
5. Then M9 (docs/CLAUDE.md).

## Files touched

`internal/modules/{cgroup,zfs,smart,truenasjobs}/`, `internal/modules/modules.go`,
`internal/report/*`, `web/js/{app,events,incidents,timeline}.js`, `deploy/*`,
`Makefile`, `docs/SPEC.md`, `CHANGELOG.md`, `testdata/*`
