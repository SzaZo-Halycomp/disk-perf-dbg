---
description: Start a session. Pull, read my status and last session note, check out my WIP branch, then continue.
argument-hint: "[topic]"
---

Start a working session so that I can continue where I (on any machine) left off, without
re-explaining anything. Optional topic: `$ARGUMENTS`.

Follow these steps in order. If a step fails, stop and tell me what happened. Do not work around it.

1. **Who am I.** Run `git config team.handle`. If it is empty, stop and tell me to run
   `./setup/bootstrap.sh`. Call the result `<handle>` below.

2. **Clean tree.** Run `git status --porcelain`. If there are uncommitted changes, stop. Show
   them and ask whether to commit, stash or keep them. Never discard them.

3. **Fetch.** Run `git fetch --prune origin`.

4. **Find my WIP branch.** Run
   `git branch -r --sort=-committerdate --list 'origin/wip/<handle>/*'`.
   - If a topic was given, use `origin/wip/<handle>/<topic>` (create it later only if I confirm).
   - Otherwise, if there is exactly one branch, use it. If there are several, list them with their
     last commit date and ask me which one. If there are none, use `main`.

5. **Check it out.**
   - WIP branch: `git switch <branch-without-origin/>` (git creates the tracking branch), then
     `git pull --ff-only`. If the pull is not a fast-forward, stop and explain.
   - main: `git switch main` and `git pull --ff-only`.

6. **Read the context**, in this order:
   - `team/status/<handle>.md`
   - The session note it links as "Last session note". If none is linked, use the newest
     `team/sessions/*/*-<handle>-*.md`.
   - Any ADR or file that the note's "Next steps" mention.
   - Skim the other people's `team/status/*.md` (skip files starting with `_`) to spot anyone
     claiming the same topic.

7. **Recap in at most 8 lines:** the branch, what was done last time, any open questions, and the
   next step. Mention collisions with other people's claims.

8. **Continue.** Start the first item under "Next" right away, unless it is ambiguous, needs a
   decision from me, or is risky (deleting, rewriting history, pushing to main). In those cases,
   ask one short question first.

Rules: follow `AGENTS.md`. Only edit my own status file. Do not push in this command.
