# Session notes

One note per working session, written by `/handoff`. Path: `YYYY-MM/YYYY-MM-DD-<handle>-<topic>.md`.
Rules: [ADR 006](../../docs/decisions/006-session-notes.md). Older months are rolled into [SUMMARY.md](SUMMARY.md).

## Note format

```markdown
# <topic>: <YYYY-MM-DD>

- **Who:** <handle> on <machine>
- **Branch:** wip/<handle>/<topic>
- **Status file:** team/status/<handle>.md

## Goal
## Done
## Decisions        (link ADRs, if any)
## Open questions
## Next steps       (numbered, the first one immediately doable)
## Files touched
```

## Monthly roll-up

When a new month starts, look at months older than the last two. For each one, add a short section
to `SUMMARY.md` (main results, decisions, and links to ADRs), then delete that month's folder in
the same PR. Git keeps the history.
