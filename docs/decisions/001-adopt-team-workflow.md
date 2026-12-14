# 001: Adopt the team workflow

- **Status:** Accepted
- **Date:** 2026-12-07
- **Author:** <handle>

## Context

Disk debug tool is built by several people on several machines, with Claude Code.

## Decision

We use team-workflow 0c456f3: AGENTS.md rules, per-person status files, session notes,
WIP branches, `/workflow-start` and `/workflow-handoff`, the gitleaks hook and CI. The reasons are in the
team-workflow repo's ADRs 001-012 (`docs/decisions/` there).

## Consequences

Changes to the shared workflow are made in team-workflow first, then re-installed here.
