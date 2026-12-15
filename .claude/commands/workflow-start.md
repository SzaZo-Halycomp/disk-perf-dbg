---
description: Start a session. Pull, read my status and last session note, check out my WIP branch, then continue.
argument-hint: "[topic]"
---

Start a working session so that I can continue where I (on any machine) left off, without
re-explaining anything. Optional topic: `$ARGUMENTS`.

Follow these steps in order. If a step fails, stop and tell me what happened. Do not work around it.

1. **Who am I.** Run `git config team.handle`. If it is empty, stop and tell me to run
   `./setup/bootstrap.sh`. Call the result `<handle>` below. Run `./setup/base-branch.sh` and call
   the result `<base>` (usually `main`; see ADR 015).

2. **Clean tree.** Run `./setup/unsaved.sh` (ADR 023). If it prints a line, an earlier session on
   this machine ended with unsaved work: show that line and offer to run the `/workflow-handoff` steps for it
   first (note, status, commit and push on its WIP branch). Then run `git status --porcelain`. If there
   are uncommitted changes, stop. Show them and ask whether to commit, stash or keep them. Never discard them.

3. **Fetch.** Run `git fetch --prune origin`.

4. **Find my WIP branch.** Run
   `git branch -r --sort=-committerdate --list 'origin/wip/<handle>/*'`.
   - If a topic was given, use `origin/wip/<handle>/<topic>`. If that branch does not exist, this is
     a new topic: ask me to confirm the name, then claim it as `/workflow-claim` does
     (`./setup/claim.sh <topic>`, see `.claude/commands/workflow-claim.md`). It creates and pushes the branch;
     skip step 5 and continue at step 6.
   - Otherwise, if there is exactly one branch, use it. If there are several, list them with their
     last commit date and ask me which one. If there are none, use `<base>`.

5. **Check it out.**
   - WIP branch: `git switch <branch-without-origin/>` (git creates the tracking branch), then
     `git pull --ff-only`. If the pull is not a fast-forward, stop and explain.
   - `<base>`: `git switch <base>` and `git pull --ff-only`. Before you start a new topic from here,
     claim it first (`./setup/claim.sh <topic>`, ADR 017), so the team sees it at once.
   - **Drift** (WIP branch only, ADR 024): run `./setup/drift.sh`. Exit 1 means it is above the
     threshold: show its output (the count and the commits that came in; `*` marks those that change
     files this branch changes) and offer to merge `<base>` in now (`git merge --no-edit origin/<base>`;
     shared-file conflicts per `docs/onboarding/merge-conflicts.md` when it exists). Do not merge
     without my yes. Exit 0: mention a `*` line in the recap if there is one, else nothing.
   - **Parallel sessions:** run `./setup/sessions.sh`. If it prints a line, another Claude session
     works in this same folder: say so and suggest a git worktree per topic before going on.

6. **Read the context**, in this order:
   - My status file on this machine: the path `./setup/status-file.sh` prints
     (`team/status/<handle>/<host>.md`, ADR 031). If it does not exist yet, read my newest file from
     `./setup/status-file.sh --all`: the work may have started on another machine.
   - The session note it links as "Last session note". If none is linked, use the newest
     `team/sessions/*/*-<handle>-*.md`.
   - Any ADR or file that the note's "Next steps" mention.
   - Skim the other people's status files, `team/status/<them>/*.md` and the old
     `team/status/<them>.md` (skip files starting with `_`), to spot anyone claiming the same topic.

   - **Lessons** (ADR 026): run `./setup/lessons.sh "<topic> <first Next step>"`. Do not read
     `docs/lessons.md` whole. If it prints lines, keep them in mind and name the most relevant one
     or two in the recap.

7. **Workflow update.** Run `./setup/workflow-update.sh --check`. If it prints "update available",
   tell me in the recap and suggest running `./setup/workflow-update.sh` (it opens a PR; ADR 022).
   Do not run the upgrade yourself. Anything else it prints needs no mention.

8. **Recap in at most 8 lines:** the branch, what was done last time, any open questions, and the
   next step. Mention collisions with other people's claims, matching lessons and an available
   workflow update.

9. **Continue.** Start the first item under "Next" right away, unless it is ambiguous, needs a
   decision from me, or is risky (deleting, rewriting history, pushing to `main` or `<base>`). In those cases,
   ask one short question first.

Rules: follow `AGENTS.md`. Only edit my own status file. Do not push in this command, except
through `./setup/claim.sh`, which pushes a new claim.
