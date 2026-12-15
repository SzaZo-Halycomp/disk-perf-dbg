# Lessons

Gotchas we hit and solved, so that nobody hits them twice (ADR 026 in team-workflow). Decisions go
in `docs/decisions/`; this file is for "X breaks when Y, do Z instead".

- One line per lesson: `- YYYY-MM-DD <handle>: <lesson>`, under a `## <area>` heading, newest first.
- Add with `./setup/lessons.sh --add "<area>" "<lesson>"`. `/workflow-handoff` asks for one, `/workflow-start` greps them.
- Append only. When a lesson turns out wrong, add `**Outdated YYYY-MM-DD <handle>:** <reason>` at the
  end of its line; do not delete it. Merges keep both sides (`merge=union` in `.gitattributes`).

## store/SQLite

- 2026-12-14 szazo: With one shared SQLite connection, a VACUUM or a full-table scan (MIN(ts) on point) blocks every collector write: a 1.2 GB DB gave minutes of 'context deadline exceeded'. Find bounds per metric through the (metric_id, ts) index, never VACUUM automatically; test maintenance on deploy/dev/test's large DB.

## core config

- 2026-12-14 szazo: Tests that need live settings must build the config with core.ParseConfig(nil), not core.DefaultConfig(): DefaultConfig leaves Config.Live nil, and /api/settings panics with a nil pointer.

## workflow-update

- 2026-12-15 szazo: setup/workflow-update.sh (install.sh) stops with 'branch wip/<handle>/team-workflow-update already exists' when the branch from the previous upgrade is still there. Check it is merged (./setup/cleanup.sh --list), delete it locally and on origin, then run the upgrade again.
