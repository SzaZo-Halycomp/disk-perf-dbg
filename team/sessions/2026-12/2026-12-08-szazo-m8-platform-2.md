# m8-platform: 2026-12-08

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m8-platform
- **Status file:** team/status/szazo.md

## Goal

Live-test truenas-jobs against the real TrueNAS and run the R9 scrub check for PR #10.

## Done

- truenas-jobs live on k3s-1 against the TrueNAS at 192.168.1.10 (`make test-up`):
  - `deploy/dev/truenas.env` (gitignored) holds `TRUENAS_URL` and `TRUENAS_API_KEY`.
  - First failure: "no route to host". Docker had given the dev network `deploy_default`
    the subnet 192.168.0.0/20, which hid the LAN. Fix: `deploy/docker-compose.dev.yml`
    pins it to `172.30.0.0/24`; fb-dev and its network were recreated (data is in the
    bind mount `deploy/dev/fbdata`).
  - Second failure: the NAS certificate is self-signed with no IP SAN. The local,
    gitignored `deploy/dev/test/config/fbmon.yaml` now has `tls_verify: false` for
    truenas-jobs (set by szazo).
  - The module is available. It reads jobs (only `config.save` about once a minute, from
    something on the NAS, not from fbmon) and `truenas.scan_running{pool=MohaiPool}`.
- R9 check: scrub started on MohaiPool, then a "hang" mark and a range report.
  - First run: R4 won at 70 % over R9 at 60 %. R4 blamed fbmon's own 10 s poller
    (172.30.0.1). The mark starts an extra fb-mon cycle, so one pause was only 6.7 s
    and the "all pauses equal" check failed.
  - Fix in `internal/report/rules.go` (`ruleClient`): a connection is a poller when
    its longest pause repeats. Test `TestR4PollerCutShort` in
    `internal/report/rules_test.go`. CHANGELOG R4 line updated.
  - Rerun of the same range: R9 is top at 60 %, and R4 does not fire.
  - Firebird (fb-dev) does not live on MohaiPool, so there was no real slowdown. R9
    fired only because the mark makes an incident window.
- `make test` and `make lint` pass. Pushed. PR #10 CI is green and its description is
  updated (`gh pr edit` fails on a Projects (classic) error, so it was saved with
  `gh api -X PATCH repos/SzaZo-Halycomp/disk-perf-dbg/pulls/10 -F body=@file`).

## Decisions

- No ADR. `tls_verify: false` stays in the local test config only.

## Open questions

- Not yet verified on TrueNAS: the txgs kstat format and smartctl without `privileged`
  (SPEC §13).
- The scrub on MohaiPool may still be running; stop it in the TrueNAS UI if unwanted.

## Next steps

1. Review and merge PR #10 (CI green, nothing left to push). szazo merges it.
2. M8 acceptance on TrueNAS (SPEC §11.1, `deploy/examples/truenas-full.yml`), with
   Firebird on a TrueNAS pool:
   - Pool txg times are visible; SMART is listed for all disks; the Firebird
     container's cgroup pressure is charted.
   - R9 with a real symptom: start a scrub on the pool that holds the database, set
     a "hang" mark, build a range report. Expected: R9 top at 75 % (60 % + a PSI or
     await hit).
3. M7 follow-up: weight await values by I/O count when aggregating.
4. M6 follow-ups: `incident_id` in event rows during an incident; lock pending from
   fb-mon too; shorter chart list on the incident detail page.
5. Delete the superseded wip/szazo/bootstrap branch (ask first).
6. Then M9 (docs/CLAUDE.md).

## Files touched

`deploy/docker-compose.dev.yml`, `internal/report/rules.go`,
`internal/report/rules_test.go`, `CHANGELOG.md`, `team/status/szazo.md`
