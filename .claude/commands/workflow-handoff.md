---
description: End a session. Write a session note, update my status, commit to my WIP branch and push.
argument-hint: "[topic]"
---

End this working session so that I, on any machine, or a teammate can continue with `/workflow-start`.
Optional topic: `$ARGUMENTS`.

Follow these steps in order. If a step fails, stop and tell me what happened.

1. **Who am I.** Run `git config team.handle`. If it is empty, stop and tell me to run
   `./setup/bootstrap.sh`. Get today's date (`date +%Y-%m-%d`), the time and `hostname`. Run
   `./setup/base-branch.sh` and call the result `<base>` (usually `main`; see ADR 015).

2. **Branch.** Run `git branch --show-current`.
   - If it is `wip/<handle>/<topic>`, stay on it.
   - Otherwise (for example on `<base>`), use the given topic, or propose a short topic (lowercase,
     dashes) from this session and ask me to confirm. Then run
     `git switch -c wip/<handle>/<topic>`, which carries the uncommitted changes along.
   - Never commit to `main` or `<base>`, and never commit to someone else's `wip/` branch.
   - **Already merged** (ADR 011): on `wip/<handle>/<topic>`, run `git status --porcelain` and
     `./setup/cleanup.sh --list`. If the tree is clean and a line starts with
     `merged  wip/<handle>/<topic>`, the topic is in `<base>` (squash merges included) and nothing
     new happened since. A commit here would never reach `<base>`, so skip steps 3 to 8: no note,
     no status change, no commit, no push. Run `./setup/usage.sh --collect --dry-run` and say that
     these rows stay in `.git/team-usage.log` until the next `/workflow-handoff` or
     `/workflow-finish` on this machine collects them. Then report in at most 3 lines: the branch
     is merged, run `git switch <base>` and `./setup/cleanup.sh` yourself, and end with
     "Nothing to save: safe to /clear." If the tree is not clean, that is new work: propose a new
     topic and go on as in "Otherwise" above, with `git switch -c wip/<handle>/<new-topic>`.

3. **Write the session note** at `team/sessions/<YYYY-MM>/<YYYY-MM-DD>-<handle>-<topic>.md`
   (add `-2`, `-3`, and so on if the file exists). Use the format in `team/sessions/README.md`.
   Keep it under about 60 lines and in English. Content:
   - **Done:** facts, with file paths. **Decisions:** link any ADRs written.
   - **Next steps:** numbered and concrete. Step 1 must be doable right away by someone with no
     memory of this chat. Write down anything you would otherwise have to re-explain.
   - Never include transcripts, secrets, tokens, `.env` values or personal data.

4. **Update my status file**: run `./setup/status-file.sh --create` and edit the path it prints,
   `team/status/<handle>/<host>.md` (ADR 031). Each machine writes only its own file; stage the old
   `team/status/<handle>.md` too if the script removed it.
   Updated (date, time, hostname), Branch, Last session note (path), Now (claimed), Next
   (same as the note's next steps), Blocked, Done recently (keep at most 5 items).

5. **Usage.** Run `./setup/usage.sh --collect`. It prints the new `team/usage/...` file, or
   "nothing new to collect". Stage that file in step 7. If it fails, tell me and continue.

6. **Other bookkeeping**, only if this session needs it: add new docs to `docs/INDEX.md`, record
   user-visible changes, and write an ADR for any approach decision. User-visible changes go in the
   fragment `changes/unreleased/<handle>-<topic>.md` when the `changes/unreleased/` folder exists
   (create or extend it; format in its `README.md`, ADR 021). Otherwise add them to `CHANGELOG.md`
   under `[Unreleased]`.
   **Lesson** (ADR 026): ask me "Any lesson worth keeping?" in one line. If this session hit a
   non-obvious problem and solved it, propose the lesson and its area with the question. Write it so a
   word search finds it: name the part, tool or symptom. If I say yes, run
   `./setup/lessons.sh --add "<area>" "<lesson>"` and stage `docs/lessons.md` (and the
   `docs/INDEX.md` row if the script asks for one). If I say no, go on.

7. **Commit.** Run `git status`. Stage only files from this session (`git add <paths>`). Never
   stage `.env` or any file that looks like a secret or a transcript. If anything looks wrong, ask.
   Commit with `wip(<topic>): <one-line summary>`. The gitleaks hook runs. If it blocks the
   commit, stop and show me the finding (redacted). Never use `--no-verify`.

8. **Push.** Run `git push -u origin wip/<handle>/<topic>`.

9. **Report in at most 5 lines:** the branch, the note path, the commit hash, and how to continue
   (`/workflow-start` or `/workflow-start <topic>` on any machine). If the topic is finished, suggest `/workflow-finish`
   (checks, final note, PR to `<base>`), but do not run it unless I ask.
   Always end with "Next: run /clear, then /workflow-start." Run `./setup/context.sh`; if it prints a value,
   add it to that line, for example "(context now: ctx 72% 144k tokens)" (ADR 020).
