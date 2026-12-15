---
description: Show who works on what. Reads every WIP branch's status file and flags overlaps with my changes.
allowed-tools: Bash(./setup/who.sh*)
---

# /workflow-who

Report output:

!`./setup/who.sh`

Show this report to me as it is. Do not run other commands and do not add a long commentary.
If it shows `OVERLAP`, add one line naming the person and files, and say that I should talk to
them before editing those files (ADR 007). For my own other branch (ADR 029), say instead that the
two branches must agree on the merge order. Do not edit anything in this command.
