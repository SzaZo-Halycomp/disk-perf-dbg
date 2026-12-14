---
description: Show how long who worked on which machine and branch, with Claude token counts.
argument-hint: "[--since YYYY-MM-DD]"
allowed-tools: Bash(./setup/usage.sh*)
---

# /workflow-hours

Report output (all time):

!`./setup/usage.sh --report`

Show this report to me as it is. If I gave arguments (`$ARGUMENTS`), for example
`--since 2026-11-01`, run `./setup/usage.sh --report --no-fetch $ARGUMENTS` and show that instead.
Do not add a long commentary and do not edit anything in this command.
