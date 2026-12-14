---
description: Monthly session-note roll-up. Summarise months older than the last two into SUMMARY.md, remove their folders, open a PR.
allowed-tools: Bash(./setup/rollup.sh*), Bash(./setup/claim.sh*), Bash(./setup/base-branch.sh), Bash(git config team.handle), Bash(git status*), Bash(git fetch*), Bash(git log*), Bash(date*)
---

# /workflow-rollup

Roll up old session notes (ADR 006, ADR 027). Months older than the last two calendar months get a
short section in `team/sessions/SUMMARY.md`; then their folders are removed. Git keeps the notes.

Follow these steps in order. If a step fails, stop and tell me what happened. Do not work around it.

1. **Who and what.** Run `git config team.handle` (empty: stop, tell me to run `./setup/bootstrap.sh`),
   `./setup/base-branch.sh` (`<base>`), `date +%Y-%m` (`<month>`) and `git status --porcelain`. If
   the tree is not clean, stop and tell me to `/workflow-handoff` or commit first. Run `git fetch --prune origin`.

2. **Months.** Run `./setup/rollup.sh`. If it prints nothing, say "nothing is due" and stop.

3. **Claim.** Run `./setup/claim.sh rollup-<month> --note "monthly session-note roll-up"`. It creates
   `wip/<handle>/rollup-<month>` from `<base>` and pushes the claim. Exit 3 means a teammate is already
   doing it: show their line and stop. Run `./setup/rollup.sh` again on the new branch: these are the
   due months from here on.

4. **Read**, per due month, every note in `team/sessions/<YYYY-MM>/`, plus the ADRs whose Date falls in
   that month and the lines in `docs/lessons.md` (if present) dated in that month.

5. **Write** one section per month into `team/sessions/SUMMARY.md`, oldest month first, after any
   sections already there. Remove the line "Nothing has been rolled up yet." if present. Format:

   ```markdown
   ## YYYY-MM

   - **Who:** handles, number of notes, topics
   - **Results:** what was built or shipped, with PR numbers when the notes name them
   - **Decisions:** one line each, with links (`../../docs/decisions/NNN-name.md`)
   - **Lessons:** what went wrong or surprised us and still matters; "none" if none
   - **Left open:** questions or next steps that no later note closed; "none" if none
   ```

   At most about 15 lines a month. Facts only: no secrets, no customer data, nothing invented. Do not
   change existing sections.

6. **Remove.** Run `./setup/rollup.sh --remove`. It refuses when a month has no `## YYYY-MM` section,
   and it never touches `team/usage/`. Show me the new SUMMARY sections and the removed folders.

7. **Commit** only `team/sessions/` with `docs: roll up session notes <first>..<last>` (the gitleaks
   hook runs; never `--no-verify`).

8. **PR.** Follow `/workflow-finish` (`.claude/commands/workflow-finish.md`) from its step 3. No changelog fragment is
   needed: a roll-up changes nothing a user of the workflow sees.

Rules: follow `AGENTS.md`. Only session folders of due months are removed; never notes of the last
two months, never `team/usage/`. Never merge the PR.
