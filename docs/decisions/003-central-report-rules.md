# 003: Report rules and sections live in the report engine, not in modules

- **Status:** Accepted
- **Date:** 2026-12-07
- **Author:** szazo

## Context

SPEC §3 gave every module two report hooks: `Rules() []Rule` (verdict rules) and
`ReportSection(ctx, range)` (its part of the report). docs/CLAUDE.md put the rule engine
and the rules in `internal/report`. Most verdicts in SPEC §7.3 combine several modules:
R1 (disk sync) reads net-latency, fb-probe, fsync-probe, disks, host and fb-trace; R2
(lock wait) reads fb-locks, fb-trace and fb-mon. Attaching such a rule to one module
would make that module read the others' tables, and the report's sections (disk,
network per client, Firebird) also cut across modules.

## Decision

- Rules R1–R11 and the report sections are written in `internal/report`.
- Each rule names the modules it needs. When none of them ran in the window, the
  rule reports "not evaluated (module X not available)"; when some ran, it uses what
  is there and lists what was missing.
- `Rules()` and `ReportSection()` are removed from the `core.Module` interface.
- A new module that adds data for a verdict adds or extends a rule in
  `internal/report`, with a fixture test there.

## Consequences

- One place to read and test every verdict; rules see all data the same way.
- Modules stay collectors and do not depend on each other's tables.
- The report engine knows module table and metric names; renaming one means
  updating `internal/report` (its fixture tests catch it).
