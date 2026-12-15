---
description: Claim a topic now. Checks teammates' claims, creates my WIP branch, writes the claim and pushes it.
argument-hint: "<topic> [#issue]"
allowed-tools: Bash(./setup/claim.sh*), Bash(./setup/who.sh*), Bash(git config team.handle), Bash(git status*)
---

# /workflow-claim

Claim a topic so that the team sees it at once, before any work (ADR 017). Arguments: `$ARGUMENTS`.

1. **Topic.** It must be lowercase letters, digits and dashes (for example `ota-update`). If the
   argument is missing or not in that form, propose one and ask me to confirm. Keep `#<issue>` if given.

2. **Note.** Write one line that says what the topic is about, from my request or this conversation.
   If you cannot tell, use no note (the script writes "claimed, not started").

3. **Run** `./setup/claim.sh <topic> [#<issue>] --note "<one line>"`. It checks teammates' claims,
   switches to `wip/<handle>/<topic>` (created from the base branch if new), writes the claim into my
   status file on this machine (`team/status/<handle>/<host>.md`, ADR 031), commits `chore(claim): <topic>` and pushes the branch.
   - **Own other claims and file overlaps** (ADR 029) never block: show those lines in the report.
   - **Exit 3:** someone claims the same or a similar topic. Show me their lines and stop. Run it
     again with `--force` only if I say so after reading them (ADR 007).
   - **Other errors** (uncommitted changes, fetch or push failed): show the message and stop. Do not
     work around it.

4. **Report in at most 3 lines:** the branch, the claim line, and whether it was pushed. Add one
   line per own other claim or overlap warning that the script printed.

Rules: follow `AGENTS.md`. Only my own status file is changed. Do not start the work itself in this
command unless I asked for it in the same message.
